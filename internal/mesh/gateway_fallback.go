//go:build !darwin

package mesh

import "net/netip"

func mappingGateway(_ netPath, local netip.Addr) netip.Addr { return guessGateway(local) }
