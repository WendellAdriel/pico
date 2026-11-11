package transport

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// OptionsFrom reads a repository's "options", PHP stream-context options, into request options. Only the
// keys Composer's curl transport passes on are read: http method, content and header, the ssl
// certificate settings, max_file_size and retry-auth-failure.
func OptionsFrom(options *phpjson.Array) Options {
	var opts Options
	if options == nil {
		return opts
	}
	if method, ok := phpjson.Path(options, "http", "method").(string); ok {
		opts.Method = method
	}
	if content := phpjson.Path(options, "http", "content"); content != nil {
		opts.Body = []byte(phpjson.ToString(content))
	}
	switch header := phpjson.Path(options, "http", "header").(type) {
	case string:
		opts.Headers = strings.Split(header, "\r\n")
	case *phpjson.Array:
		for _, line := range header.Values() {
			opts.Headers = append(opts.Headers, phpjson.ToString(line))
		}
	}
	ssl := func(key string) string { return phpjson.ToString(phpjson.Path(options, "ssl", key)) }
	opts.SSL = SSLOptions{CAFile: ssl("cafile"), CAPath: ssl("capath"), LocalCert: ssl("local_cert"), LocalPK: ssl("local_pk"), Passphrase: ssl("passphrase")}
	if v := phpjson.Path(options, "ssl", "verify_peer"); v != nil {
		b := phpjson.Truthy(v)
		opts.SSL.VerifyPeer = &b
	}
	if v := phpjson.Path(options, "ssl", "verify_peer_name"); v != nil {
		b := phpjson.Truthy(v)
		opts.SSL.VerifyPeerName = &b
	}
	if v, ok := options.GetString("max_file_size"); ok && v != nil {
		opts.MaxFileSize = phpjson.ToInt(v)
	}
	if v, ok := options.GetString("retry-auth-failure"); ok && v != nil && !phpjson.Truthy(v) {
		opts.NoAuthRetry = true
	}
	return opts
}

// WithHeader returns a copy of the options with one more header line.
func (o Options) WithHeader(line string) Options {
	o.Headers = append(slices.Clip(o.Headers), line)
	return o
}
