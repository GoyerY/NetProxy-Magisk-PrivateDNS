package provider

import "slices"

type SubscriptionDNSServer struct {
	Type   string `json:"type"`
	Server string `json:"server"`
	Port   uint16 `json:"port,omitempty"`
	Path   string `json:"path,omitempty"`
}

type SubscriptionDNS struct {
	Servers      []SubscriptionDNSServer `json:"servers,omitempty"`
	NodeSuffixes []string                `json:"node_suffixes,omitempty"`
}

func SameSubscriptionDNS(a, b *SubscriptionDNS) bool {
	var sa, sb SubscriptionDNS
	if a != nil {
		sa = *a
	}
	if b != nil {
		sb = *b
	}
	if len(sa.Servers) == 0 && len(sb.Servers) == 0 {
		return true
	}
	return slices.Equal(sa.Servers, sb.Servers) && slices.Equal(sa.NodeSuffixes, sb.NodeSuffixes)
}
