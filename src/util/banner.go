package util

import (
	"fmt"
	"strings"
)

// BannerProto resolves the scheme shown on the banner from the TLS state.
func BannerProto(useTLS bool) string {
	if useTLS {
		return "https"
	}
	return "http"
}

// BannerListenURL formats a resolved host and listener port for the banner.
func BannerListenURL(proto, host string, port int) string {
	if host == "" {
		return ""
	}
	if strings.Count(host, ":") > 1 && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if (proto == "http" && port == 80) || (proto == "https" && port == 443) {
		return proto + "://" + host
	}
	return fmt.Sprintf("%s://%s:%d", proto, host, port)
}
