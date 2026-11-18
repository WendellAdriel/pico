package transport

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpurl"
)

// NoProxy is Composer's NoProxyPattern: the hosts that no_proxy sends around the proxy.
type NoProxy struct {
	hostNames []string
	all       bool
	rules     []*noProxyData
}

type noProxyData struct {
	name string
	port int
	ip   *noProxyIP
}

type noProxyIP struct {
	addr    [16]byte
	netmask *[16]byte
}

var noProxySeparators = lazyregexp.New(`[\s\v,]+`)

// NewNoProxy parses a no_proxy value: hosts, domains, IPs and CIDR ranges separated by commas or spaces.
func NewNoProxy(pattern string) *NoProxy {
	var names []string
	for _, name := range noProxySeparators.Split(pattern, -1) {
		if name != "" {
			names = append(names, name)
		}
	}
	n := &NoProxy{hostNames: names, all: len(names) == 0 || names[0] == "*"}
	for _, name := range names {
		n.rules = append(n.rules, noProxyRule(name))
	}
	return n
}

// Match reports whether rawURL is excluded from proxying.
func (n *NoProxy) Match(rawURL string) bool {
	if n.all {
		return true
	}
	target := noProxyTarget(rawURL)
	if target == nil {
		return false
	}
	for _, rule := range n.rules {
		if rule != nil && rule.match(target) {
			return true
		}
	}
	return false
}

func noProxyTarget(rawURL string) *noProxyData {
	u := phpurl.Parse(rawURL)
	if u == nil || u.Host == nil || *u.Host == "" || *u.Host == "0" {
		return nil
	}
	port := 0
	if u.HasPort {
		port = u.Port
	}
	if port == 0 {
		scheme := ""
		if u.Scheme != nil {
			scheme = strings.ToLower(*u.Scheme)
		}
		switch scheme {
		case "http":
			port = 80
		case "https":
			port = 443
		}
	}
	hostName := *u.Host
	if port != 0 {
		hostName += ":" + strconv.Itoa(port)
	}
	host, port, ok := splitHostPort(hostName)
	if !ok {
		return nil
	}
	ip, ok := noProxyIPData(host, false)
	if !ok {
		return nil
	}
	return newNoProxyData(host, port, ip)
}

func noProxyRule(hostName string) *noProxyData {
	host, port, ok := splitHostPort(hostName)
	if !ok {
		return nil
	}
	ip, ok := noProxyIPData(host, true)
	if !ok {
		return nil
	}
	return newNoProxyData(host, port, ip)
}

func newNoProxyData(host string, port int, ip *noProxyIP) *noProxyData {
	return &noProxyData{name: "." + strings.TrimLeft(host, "."), port: port, ip: ip}
}

func (rule *noProxyData) match(target *noProxyData) bool {
	var match bool
	if rule.ip != nil {
		if target.ip == nil {
			return false
		}
		if rule.ip.netmask != nil {
			for i := range 16 {
				if rule.ip.addr[i]&rule.ip.netmask[i] != target.ip.addr[i]&rule.ip.netmask[i] {
					return false
				}
			}
			return true
		}
		match = rule.ip.addr == target.ip.addr
	} else {
		haystack := target.name
		if len(rule.name) <= len(haystack) {
			haystack = haystack[len(haystack)-len(rule.name):]
		}
		match = asciiEqualFold(haystack, rule.name)
	}
	if match && rule.port != 0 {
		match = rule.port == target.port
	}
	return match
}

// noProxyIPData is ipCheckData: ok is false for an invalid CIDR, and ip is nil for a host name.
func noProxyIPData(host string, allowPrefix bool) (*noProxyIP, bool) {
	prefix := -1
	if slash := strings.IndexByte(host, '/'); slash >= 0 {
		rest := host[slash+1:]
		if next := strings.IndexByte(rest, '/'); next >= 0 {
			rest = rest[:next]
		}
		host = host[:slash]
		n, valid := filterInt(rest, 0, 128)
		if !allowPrefix || !valid {
			return nil, false
		}
		prefix = int(n)
	}
	addr, valid := filterIP(host)
	if !valid {
		return nil, prefix < 0
	}
	size := 16
	if addr.Is4() {
		size = 4
	}
	ip := &noProxyIP{addr: addr.As16()}
	if prefix < 0 {
		return ip, true
	}
	if prefix > size*8 {
		return nil, false
	}
	var mask [16]byte
	offset := 16 - size
	if size == 4 {
		mask[10], mask[11] = 0xff, 0xff
	}
	for i := range size {
		bits := min(max(prefix-8*i, 0), 8)
		mask[offset+i] = byte(0xff ^ (0xff >> bits))
	}
	for i := range 16 {
		ip.addr[i] &= mask[i]
	}
	ip.netmask = &mask
	return ip, true
}

// splitHostPort is NoProxyPattern::splitHostPort, including its [ipv6]:port form.
func splitHostPort(hostName string) (string, int, bool) {
	ip6 := ""
	if hostName[0] == '[' {
		index := strings.IndexByte(hostName, ']')
		if index < 3 {
			return "", 0, false
		}
		ip6 = hostName[1:index]
		hostName = hostName[index+1:]
		if strings.ContainsAny(hostName, "[]") || strings.Count(hostName, ":") > 1 {
			return "", 0, false
		}
	}
	port := 0
	if strings.Count(hostName, ":") == 1 {
		index := strings.IndexByte(hostName, ':')
		n, ok := filterInt(hostName[index+1:], 1, 65535)
		if !ok {
			return "", 0, false
		}
		port = int(n)
		hostName = hostName[:index]
	}
	return ip6 + hostName, port, true
}

// filterInt is filter_var with FILTER_VALIDATE_INT and a range.
func filterInt(s string, lo, hi int64) (int64, bool) {
	s = strings.Trim(s, " \t\r\v\n")
	digits := strings.TrimLeft(s, "+-")
	if len(s)-len(digits) > 1 || digits == "" || (digits[0] == '0' && len(digits) > 1) {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

// filterIP is filter_var with FILTER_VALIDATE_IP.
func filterIP(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr, true
}

// Proxy is the proxy Composer's ProxyManager picks for one request.
type Proxy struct {
	URL *url.URL
	// Authorization is the Proxy-Authorization value for a proxy URL with credentials.
	Authorization string
	SafeURL       string
	// Status explains a skipped proxy, such as "excluded by no_proxy".
	Status string
}

// Proxies is Composer's ProxyManager: http_proxy, https_proxy and no_proxy from the environment.
type Proxies struct {
	err     error
	http    *proxyItem
	https   *proxyItem
	noProxy *NoProxy
}

type proxyItem struct {
	url           *url.URL
	authorization string
	safeURL       string
}

// NewProxies reads the proxy variables through getenv, lower case before upper case.
func NewProxies(getenv func(string) string) *Proxies {
	p := &Proxies{}
	p.err = p.load(getenv)
	return p
}

func (p *Proxies) load(getenv func(string) string) error {
	var err error
	for _, name := range []string{"http_proxy", "cgi_http_proxy"} {
		if value, envName := proxyEnv(getenv, name); value != "" && p.http == nil {
			if p.http, err = newProxyItem(value, envName); err != nil {
				return err
			}
		}
	}
	if value, envName := proxyEnv(getenv, "https_proxy"); value != "" {
		if p.https, err = newProxyItem(value, envName); err != nil {
			return err
		}
	}
	if value, _ := proxyEnv(getenv, "no_proxy"); value != "" {
		p.noProxy = NewNoProxy(value)
	}
	return nil
}

func proxyEnv(getenv func(string) string, name string) (string, string) {
	for _, candidate := range []string{strings.ToLower(name), strings.ToUpper(name)} {
		if value := getenv(candidate); value != "" {
			return value, candidate
		}
	}
	return "", ""
}

// HasProxy reports whether an http or https proxy is set.
func (p *Proxies) HasProxy() bool {
	return p.http != nil || p.https != nil
}

// For returns the proxy for requestURL, nil when none applies.
func (p *Proxies) For(requestURL string) (*Proxy, error) {
	if p.err != nil {
		return nil, &TransportError{Message: "Unable to use a proxy: " + p.err.Error()}
	}
	var item *proxyItem
	switch strings.ToLower(Scheme(requestURL)) {
	case "http":
		item = p.http
	case "https":
		item = p.https
	}
	if item == nil {
		return nil, nil
	}
	if p.noProxy != nil && p.noProxy.Match(requestURL) {
		return &Proxy{Status: "excluded by no_proxy"}, nil
	}
	return &Proxy{URL: item.url, Authorization: item.authorization, SafeURL: item.safeURL, Status: item.safeURL}, nil
}

// newProxyItem is Composer's ProxyItem: it validates a proxy URL and keeps its decoded credentials.
func newProxyItem(proxyURL, envName string) (*proxyItem, error) {
	syntaxError := fmt.Errorf("unsupported `%s` syntax", envName)
	if strings.ContainsAny(proxyURL, "\r\n\t") {
		return nil, syntaxError
	}
	parts := phpurl.Parse(proxyURL)
	if parts == nil {
		return nil, syntaxError
	}
	if parts.Host == nil {
		return nil, errors.New("unable to find proxy host in " + envName)
	}
	scheme := "http"
	if parts.Scheme != nil {
		scheme = strings.ToLower(*parts.Scheme)
	}
	safe, authorization := "", ""
	if parts.User != nil {
		safe = "***"
		raw := *parts.User
		auth := phpurl.RawURLDecode(*parts.User)
		if parts.Pass != nil {
			safe += ":***"
			raw += ":" + *parts.Pass
			auth += ":" + phpurl.RawURLDecode(*parts.Pass)
		}
		safe += "@"
		if raw != "" {
			authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
		}
	}
	port := -1
	switch {
	case parts.HasPort:
		port = parts.Port
	case scheme == "http":
		port = 80
	case scheme == "https":
		port = 443
	}
	if port < 0 {
		return nil, errors.New("unable to find proxy port in " + envName)
	}
	if port == 0 {
		return nil, errors.New("port 0 is reserved in " + envName)
	}
	hostPort := *parts.Host + ":" + strconv.Itoa(port)
	return &proxyItem{
		url:           &url.URL{Scheme: scheme, Host: hostPort},
		authorization: authorization,
		safeURL:       scheme + "://" + safe + hostPort,
	}, nil
}

// asciiEqualFold compares like PHP's stripos and strcasecmp, folding ASCII letters only.
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
