package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultBrandName = "Kinpin"
	maxBrandImage    = 2 << 20
)

type branding struct {
	name, color string
	logo, icon  brandImage
}

type brandImage struct {
	Data      []byte `json:"data"`
	MediaType string `json:"mediaType"`
}

type brandPage struct {
	Name          string
	LogoURL       string
	IconURL       string
	ThemeColor    string
	CustomColor   bool
	GatewayDomain string
}

func readBranding() (branding, error) {
	b := branding{
		name:  strings.TrimSpace(os.Getenv("KINPIN_BRAND_NAME")),
		color: strings.TrimSpace(os.Getenv("KINPIN_BRAND_COLOR")),
	}
	if !validBrandName(b.name) {
		return branding{}, fmt.Errorf("KINPIN_BRAND_NAME must be at most 48 printable characters")
	}
	if b.color != "" {
		color, ok := parseBrandColor(b.color)
		if !ok {
			return branding{}, fmt.Errorf("KINPIN_BRAND_COLOR must use the form #RRGGBB")
		}
		b.color = color.hex()
	}
	var err error
	b.logo, err = readBrandImage("KINPIN_BRAND_LOGO_FILE")
	if err != nil {
		return branding{}, err
	}
	b.icon, err = readBrandImage("KINPIN_BRAND_ICON_FILE")
	if err != nil {
		return branding{}, err
	}
	return b, nil
}

func validBrandName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 48 &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func readBrandImage(key string) (brandImage, error) {
	filename := os.Getenv(key)
	if filename == "" {
		return brandImage{}, nil
	}
	info, err := os.Stat(filename)
	if err != nil {
		return brandImage{}, fmt.Errorf("%s: %w", key, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxBrandImage {
		return brandImage{}, fmt.Errorf("%s must be a regular image file of at most 2 MiB", key)
	}
	file, err := os.Open(filename)
	if err != nil {
		return brandImage{}, fmt.Errorf("%s: %w", key, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBrandImage+1))
	if err != nil || len(data) == 0 || len(data) > maxBrandImage {
		return brandImage{}, fmt.Errorf("%s must be a readable image file of at most 2 MiB", key)
	}

	image, err := parseBrandImage(filename, data)
	if err != nil {
		return brandImage{}, fmt.Errorf("%s: %w", key, err)
	}
	return image, nil
}

func parseBrandImage(filename string, data []byte) (brandImage, error) {
	if len(data) == 0 || len(data) > maxBrandImage {
		return brandImage{}, fmt.Errorf("image must be at most 2 MiB")
	}
	mediaType := http.DetectContentType(data)
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".svg":
		var root struct{ XMLName xml.Name }
		if xml.Unmarshal(data, &root) == nil && root.XMLName.Local == "svg" &&
			(root.XMLName.Space == "" || root.XMLName.Space == "http://www.w3.org/2000/svg") {
			return brandImage{Data: data, MediaType: "image/svg+xml"}, nil
		}
	case ".png":
		if mediaType == "image/png" {
			return brandImage{Data: data, MediaType: mediaType}, nil
		}
	case ".webp":
		if mediaType == "image/webp" {
			return brandImage{Data: data, MediaType: mediaType}, nil
		}
	case ".jpg", ".jpeg":
		if mediaType == "image/jpeg" {
			return brandImage{Data: data, MediaType: mediaType}, nil
		}
	case ".ico":
		if mediaType == "image/x-icon" || mediaType == "image/vnd.microsoft.icon" {
			return brandImage{Data: data, MediaType: "image/x-icon"}, nil
		}
	}
	return brandImage{}, fmt.Errorf("use a PNG, WebP, JPEG, SVG or ICO image")
}

type brandTheme struct {
	page       brandPage
	css        []byte
	logo, icon brandImage
}

func (b branding) theme(domain string) brandTheme {
	view := brandPage{
		Name: b.name, ThemeColor: b.color, IconURL: "/assets/kinpin.svg", GatewayDomain: domain,
	}
	if view.Name == "" {
		view.Name = defaultBrandName
	}
	if view.ThemeColor == "" {
		view.ThemeColor = "#f7f6f1"
	}
	if b.logo.Data != nil {
		view.LogoURL = "/brand/logo"
	}
	icon := b.icon
	if icon.Data == nil {
		icon = b.logo
	}
	var css []byte
	if fill, ok := parseBrandColor(b.color); ok {
		view.CustomColor = true
		palette := buildBrandPalette(fill)
		css = palette.css
		if icon.Data == nil {
			icon = palette.icon
		}
	}
	if icon.Data != nil {
		view.IconURL = "/brand/favicon"
	}
	return brandTheme{page: view, css: css, logo: b.logo, icon: icon}
}

func (image brandImage) serve(w http.ResponseWriter, r *http.Request) {
	if image.Data == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", image.MediaType)
	if image.MediaType == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(image.Data))
}

type brandRGB [3]float64

func parseBrandColor(value string) (brandRGB, bool) {
	if len(value) != 7 || value[0] != '#' {
		return brandRGB{}, false
	}
	packed, err := strconv.ParseUint(value[1:], 16, 24)
	if err != nil {
		return brandRGB{}, false
	}
	return brandRGB{float64(packed>>16) / 255, float64(packed>>8&255) / 255, float64(packed&255) / 255}, true
}

func (c brandRGB) hex() string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c[0]*255)), int(math.Round(c[1]*255)), int(math.Round(c[2]*255)))
}

func (c brandRGB) mix(other brandRGB, weight float64) brandRGB {
	return brandRGB{
		c[0]*(1-weight) + other[0]*weight,
		c[1]*(1-weight) + other[1]*weight,
		c[2]*(1-weight) + other[2]*weight,
	}
}

func (c brandRGB) luminance() float64 {
	weights := [...]float64{.2126, .7152, .0722}
	var result float64
	for i, v := range c {
		if v <= .04045 {
			result += weights[i] * v / 12.92
		} else {
			result += weights[i] * math.Pow((v+.055)/1.055, 2.4)
		}
	}
	return result
}

type brandPalette struct {
	css  []byte
	icon brandImage
}

func buildBrandPalette(fill brandRGB) brandPalette {
	black, white := brandRGB{}, brandRGB{1, 1, 1}
	onFill, hover := black, fill.mix(white, .15)
	if fill.luminance() < .179 {
		onFill, hover = white, fill.mix(black, .15)
	}
	paper, _ := parseBrandColor("#f7f6f1")
	contrastLimit := (paper.luminance()+.05)/4.6 - .05
	link := fill
	for link.luminance() > contrastLimit {
		link = link.mix(black, .08)
	}
	css := fmt.Sprintf(`:root {
  --brand-fill: %s;
  --brand-foreground: %s;
  --brand-fill-hover: %s;
  --brand-link: %s;
  --brand-link-hover: %s;
  --brand-wash: %s;
  --brand-highlight: %s;
}
`, fill.hex(), onFill.hex(), hover.hex(), link.hex(), link.mix(black, .16).hex(), fill.mix(white, .88).hex(), fill.mix(white, .68).hex())
	favicon := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32">
  <rect width="32" height="32" rx="8" fill="%s"/>
  <path d="M8 11h9M8 20h16" fill="none" stroke="%s" stroke-width="4" stroke-linecap="round"/>
</svg>`, fill.hex(), onFill.hex())
	return brandPalette{css: []byte(css), icon: brandImage{Data: []byte(favicon), MediaType: "image/svg+xml"}}
}

type brandEdits struct {
	Name  string      `json:"name,omitempty"`
	Color string      `json:"color,omitempty"`
	Logo  *brandImage `json:"logo,omitempty"`
	Icon  *brandImage `json:"icon,omitempty"`
}

type brandState struct {
	mu       sync.RWMutex
	file     string
	domain   string
	defaults branding
	edits    brandEdits
	current  brandTheme
}

const maxBrandSettings = 6 << 20

func openBrandState(file, domain string, defaults branding) (*brandState, error) {
	state := &brandState{file: file, domain: domain, defaults: defaults}
	if file != "" {
		input, err := os.Open(file)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err == nil {
			defer input.Close()
			data, err := io.ReadAll(io.LimitReader(input, maxBrandSettings+1))
			if err != nil || len(data) > maxBrandSettings || json.Unmarshal(data, &state.edits) != nil || !state.edits.valid() {
				return nil, fmt.Errorf("invalid saved brand settings")
			}
		}
	}
	state.current = state.resolve(state.edits)
	return state, nil
}

func (edits brandEdits) valid() bool {
	if !validBrandName(edits.Name) {
		return false
	}
	if _, ok := parseBrandColor(edits.Color); edits.Color != "" && !ok {
		return false
	}
	extensions := map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp",
		"image/svg+xml": ".svg", "image/x-icon": ".ico",
	}
	for _, image := range []*brandImage{edits.Logo, edits.Icon} {
		if image != nil {
			if _, err := parseBrandImage("saved"+extensions[image.MediaType], image.Data); err != nil {
				return false
			}
		}
	}
	return true
}

func (s *brandState) resolve(edits brandEdits) brandTheme {
	current := s.defaults
	if edits.Name != "" {
		current.name = edits.Name
	}
	if edits.Color != "" {
		current.color = edits.Color
	}
	if edits.Logo != nil {
		current.logo = *edits.Logo
	}
	if edits.Icon != nil {
		current.icon = *edits.Icon
	}
	return current.theme(s.domain)
}

func (s *brandState) theme() brandTheme {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

type brandDetails struct {
	Name         string `json:"name"`
	Color        string `json:"color"`
	LogoURL      string `json:"logoUrl"`
	IconURL      string `json:"iconUrl"`
	UploadedLogo bool   `json:"uploadedLogo"`
	UploadedIcon bool   `json:"uploadedIcon"`
}

func (s *brandState) details() brandDetails {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.detailsLocked()
}

func (s *brandState) detailsLocked() brandDetails {
	page := s.current.page
	details := brandDetails{Name: page.Name, LogoURL: page.LogoURL, IconURL: page.IconURL,
		UploadedLogo: s.edits.Logo != nil, UploadedIcon: s.edits.Icon != nil}
	if page.CustomColor {
		details.Color = page.ThemeColor
	}
	return details
}

type brandUpload struct {
	Filename string `json:"filename"`
	Data     []byte `json:"data"`
}

type brandUpdate struct {
	Name      string       `json:"name"`
	Color     string       `json:"color"`
	Logo      *brandUpload `json:"logo,omitempty"`
	Icon      *brandUpload `json:"icon,omitempty"`
	ResetLogo bool         `json:"resetLogo,omitempty"`
	ResetIcon bool         `json:"resetIcon,omitempty"`
}

func (s *brandState) update(input brandUpdate, logo, icon *brandImage) (brandDetails, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.edits
	next.Name, next.Color = input.Name, input.Color
	if input.ResetLogo || logo != nil {
		next.Logo = logo
	}
	if input.ResetIcon || icon != nil {
		next.Icon = icon
	}
	if s.file != "" {
		if err := writeStateFile(s.file, next); err != nil {
			return brandDetails{}, err
		}
	}
	s.edits, s.current = next, s.resolve(next)
	return s.detailsLocked(), nil
}

func (s *hostingHandler) registerBrand() {
	s.admin.HandleFunc("GET /brand.css", func(w http.ResponseWriter, r *http.Request) {
		css := s.brand.theme().css
		if css == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		http.ServeContent(w, r, "brand.css", time.Time{}, bytes.NewReader(css))
	})
	s.admin.HandleFunc("GET /brand/logo", func(w http.ResponseWriter, r *http.Request) {
		s.brand.theme().logo.serve(w, r)
	})
	s.admin.HandleFunc("GET /brand/favicon", func(w http.ResponseWriter, r *http.Request) {
		s.brand.theme().icon.serve(w, r)
	})
	s.admin.HandleFunc("GET /api/v1/admin/brand", s.getBrand)
	s.admin.HandleFunc("PUT /api/v1/admin/brand", s.updateBrand)
}

func (s *hostingHandler) getBrand(w http.ResponseWriter, r *http.Request) {
	if !accessForRequest(r).admin {
		writeError(w, http.StatusForbidden, "administrator access required")
		return
	}
	writeJSON(w, http.StatusOK, s.brand.details())
}

func (s *hostingHandler) updateBrand(w http.ResponseWriter, r *http.Request) {
	if !accessForRequest(r).admin {
		writeError(w, http.StatusForbidden, "administrator access required")
		return
	}
	var input *brandUpdate
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBrandSettings))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input == nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid brand settings")
		return
	}
	input.Name, input.Color = strings.TrimSpace(input.Name), strings.TrimSpace(input.Color)
	if !validBrandName(input.Name) {
		writeErrorCode(w, http.StatusBadRequest, "invalid_brand_name", "use at most 48 printable characters")
		return
	}
	if input.Color != "" {
		color, ok := parseBrandColor(input.Color)
		if !ok {
			writeErrorCode(w, http.StatusBadRequest, "invalid_brand_color", "use a color of the form #RRGGBB")
			return
		}
		input.Color = color.hex()
	}
	var logo, icon *brandImage
	for _, field := range []struct {
		upload *brandUpload
		target **brandImage
	}{{input.Logo, &logo}, {input.Icon, &icon}} {
		if field.upload == nil {
			continue
		}
		image, err := parseBrandImage(field.upload.Filename, field.upload.Data)
		if err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_brand_image", err.Error())
			return
		}
		*field.target = &image
	}
	details, err := s.brand.update(*input, logo, icon)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save brand settings")
		return
	}
	writeJSON(w, http.StatusOK, details)
}
