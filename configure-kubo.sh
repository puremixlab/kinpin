#!/bin/sh
set -eu

ipfs config Addresses.API /ip4/127.0.0.1/tcp/5001
ipfs config Addresses.Gateway /ip4/127.0.0.1/tcp/8080
if [ "${KINPIN_SWARM_WEBSOCKET:-false}" = true ]; then
  # Kinpin and Kubo share a network namespace. Keep the swarm WebSocket on loopback.
  update_addresses() {
    addresses=$(ipfs config "$1") || return
    printf '%s\n' "$addresses" | awk -v address="$2" -v add="$3" '
      BEGIN { printf "[" }
      {
        while (match($0, /"[^"]+"/)) {
          entry = substr($0, RSTART + 1, RLENGTH - 2)
          $0 = substr($0, RSTART + RLENGTH)
          if (entry == address) continue
          printf "%s\"%s\"", comma, entry
          comma = ","
        }
      }
      END {
        if (add == "true") printf "%s\"%s\"", comma, address
        print "]"
      }'
  }
  swarm_addresses=$(update_addresses Addresses.Swarm /ip4/127.0.0.1/tcp/4002/ws true)
  swarm_filters=$(update_addresses Swarm.AddrFilters /ip4/127.0.0.0/ipcidr/8 false)
  ipfs config --json Addresses.Swarm "$swarm_addresses"
  ipfs config --json Swarm.AddrFilters "$swarm_filters"
fi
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
