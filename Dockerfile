FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY settings ./settings
COPY comments ./comments
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /kinpage-hosting . && \
    install -d -m 0700 -o 65532 -g 65532 /state && \
    install -m 0600 -o 65532 -g 65532 /dev/null /state/.keep

FROM scratch
COPY --from=build /kinpage-hosting /kinpage-hosting
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /state /state
USER 65532:65532
ENTRYPOINT ["/kinpage-hosting"]
