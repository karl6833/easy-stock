package httpapi

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

func isLoopbackHostname(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeOrigin(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
}

func parseAllowedOrigins(values []string) map[string]struct{} {
	allowed := make(map[string]struct{}, len(values))
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			if normalized := normalizeOrigin(item); normalized != "" {
				allowed[normalized] = struct{}{}
			}
		}
	}
	return allowed
}

func requestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := strings.TrimSpace(r.Host)
	if host == "" && r.URL != nil {
		host = strings.TrimSpace(r.URL.Host)
	}
	return host
}

// sameOriginRequest 判断 Origin 与请求 Host 是否同源。反向代理必须保留
// Host（例如 Nginx proxy_set_header Host $http_host），否则这里无法识别站点域名。
func sameOriginRequest(r *http.Request, origin *url.URL) bool {
	if r == nil || origin == nil {
		return false
	}
	host := requestHost(r)
	if host == "" {
		return false
	}
	originHost := origin.Host
	// 浏览器不会在 Host/Origin 里带默认端口，但反向代理可能显式补上；
	// 归一化掉默认端口后再比较，避免 http://a:80 与 a 被误判为不同源。
	if (origin.Scheme == "http" && strings.HasSuffix(strings.ToLower(originHost), ":80")) ||
		(origin.Scheme == "https" && strings.HasSuffix(strings.ToLower(originHost), ":443")) {
		originHost = originHost[:strings.LastIndex(originHost, ":")]
	}
	if (origin.Scheme == "http" && strings.HasSuffix(strings.ToLower(host), ":80")) ||
		(origin.Scheme == "https" && strings.HasSuffix(strings.ToLower(host), ":443")) {
		host = host[:strings.LastIndex(host, ":")]
	}
	return strings.EqualFold(strings.TrimSuffix(originHost, "."), strings.TrimSuffix(host, "."))
}

func (s *Server) allowedBrowserOrigin(r *http.Request, origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	if origin == "null" || strings.EqualFold(origin, "file://") {
		// Packaged Electron file:// pages send Origin: null for fetch/XHR and
		// Origin: file:// for WebSocket handshakes, authenticating with s.token.
		return s.token != ""
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return false
	}
	if isLoopbackHostname(parsed.Hostname()) {
		return true
	}
	if _, ok := s.allowedOrigins[normalizeOrigin(origin)]; ok {
		return true
	}
	return sameOriginRequest(r, parsed)
}

func (s *Server) checkWebSocketOrigin(r *http.Request) bool {
	return s.allowedBrowserOrigin(r, r.Header.Get("Origin"))
}

func (s *Server) withCORS(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		w.Header().Set("Vary", "Origin")
		if s.allowedBrowserOrigin(r, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
	}
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-A-Stock-Token, X-Request-ID")
	w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
}

func (s *Server) authorized(r *http.Request) bool {
	if s.token == "" || r.URL.Path == "/api/health" || r.Method == http.MethodOptions {
		return true
	}
	if r.URL.Query().Get("token") == s.token {
		return true
	}
	if r.Header.Get("X-A-Stock-Token") == s.token {
		return true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(auth, "Bearer ") && strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")) == s.token {
		return true
	}
	return false
}
