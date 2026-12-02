#!/bin/sh
set -eu

ipfs config Addresses.API /ip4/127.0.0.1/tcp/5001
ipfs config Addresses.Gateway /ip4/127.0.0.1/tcp/8080
ipfs config --json Gateway.NoFetch true
ipfs config --json Gateway.NoDNSLink true
ipfs config --json Gateway.ExposeRoutingAPI false
ipfs config --json Gateway.DisableHTMLErrors true
ipfs config --json Gateway.PublicGateways '{
  "kinpage-sites.internal": {
    "Paths": ["/ipfs"],
    "UseSubdomains": false,
    "NoDNSLink": true,
    "DeserializedResponses": true
  }
}'
ipfs config --json DNS.Resolvers "{\"eth.\":\"$KINPAGE_HOSTING_ENS_DOH\"}"
