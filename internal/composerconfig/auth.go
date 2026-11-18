package composerconfig

import (
	"fmt"
	"slices"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Credentials are the username and password Composer sends to a host.
type Credentials struct {
	Username string
	Password *string
}

// Authentications holds the credentials per host, as Composer's IO does.
type Authentications map[string]Credentials

// LoadAuthentications reads the credentials in config, as BaseIO::loadConfiguration does. Hosts with
// tokens but missing from github-domains, gitlab-domains or forgejo-domains are added to them.
func LoadAuthentications(config *Config, out Output) (Authentications, error) {
	auths := Authentications{}
	write := func(v ui.Verbosity, message string) {
		if out != nil {
			out.WriteErrorAt(v, message)
		}
	}
	notify := func(n ui.Notice) {
		if out != nil {
			ui.Report(out, ui.Normal, n)
		}
	}
	set := func(host, username string, password *string) {
		if current, ok := auths[host]; ok {
			if current.Username == username && equalPointers(current.Password, password) {
				return
			}
			notify(ui.Warning("<warning>Warning: You should avoid overwriting already defined auth settings for "+host+".</warning>",
				ui.Escape("Credentials for "+host+" set twice"), "The later setting replaces the earlier one."))
		}
		auths[host] = Credentials{Username: username, Password: password}
	}
	entries := func(key string) (*phpjson.Array, error) {
		v, err := config.Get(key, 0)
		if err != nil {
			return nil, err
		}
		a, _ := v.(*phpjson.Array)
		return a, nil
	}
	addDomain := func(listKey, host string) error {
		domains, err := entries(listKey)
		if err != nil || slices.ContainsFunc(domains.Values(), func(v any) bool { return v == host }) {
			return err
		}
		write(ui.Debug, host+" is not in the configured "+listKey+", adding it implicitly as authentication is configured for this domain")
		return config.Merge(phpjson.Pair("config", phpjson.Pair(listKey, phpjson.Merge(domains.ToArray(), phpjson.List(host)))), "implicit-due-to-auth")
	}

	for _, step := range []struct {
		key    string
		domain string
		apply  func(host string, value any)
	}{
		{"bitbucket-oauth", "", func(host string, v any) {
			set(host, field(v, "consumer-key"), ptr(field(v, "consumer-secret")))
		}},
		{"github-oauth", "github", func(host string, v any) { set(host, phpjson.ToString(v), ptr("x-oauth-basic")) }},
		{"gitlab-oauth", "gitlab", func(host string, v any) {
			if _, ok := v.(*phpjson.Array); ok {
				v = field(v, "token")
			}
			set(host, phpjson.ToString(v), ptr("oauth2"))
		}},
		{"gitlab-token", "gitlab", func(host string, v any) {
			if _, ok := v.(*phpjson.Array); ok {
				set(host, field(v, "username"), ptr(field(v, "token")))
				return
			}
			set(host, phpjson.ToString(v), ptr("private-token"))
		}},
		{"forgejo-token", "forgejo", func(host string, v any) { set(host, field(v, "username"), ptr(field(v, "token"))) }},
		{"http-basic", "", func(host string, v any) { set(host, field(v, "username"), optionalField(v, "password")) }},
		{"bearer", "", func(host string, v any) { set(host, phpjson.ToString(v), ptr("bearer")) }},
		{"custom-headers", "", func(host string, v any) {
			if v != nil {
				set(host, phpjson.MustEncode(v, 0), ptr("custom-headers"))
			}
		}},
		{"client-certificate", "", func(host string, v any) {
			options := phpjson.NewArray()
			for _, name := range []string{"local_cert", "local_pk", "passphrase"} {
				if value := phpjson.Path(v, name); value != nil {
					options.SetString(name, value)
				}
			}
			if !options.Has("local_cert") {
				notify(ui.Warning(fmt.Sprintf("<warning>Warning: Client certificate configuration is missing key `local_cert` for %s.</warning>", host),
					ui.Escape("Client certificate for "+host+" ignored"), "Its client-certificate setting has no local_cert."))
				return
			}
			set(host, "client-certificate", ptr(phpjson.MustEncode(options, 0)))
		}},
	} {
		hosts, err := entries(step.key)
		if err != nil {
			return nil, err
		}
		for i, k := range slices.Clone(hosts.Keys()) {
			host := k.String()
			if step.domain != "" && host != step.domain+".com" || step.domain == "forgejo" {
				if err := addDomain(step.domain+"-domains", host); err != nil {
					return nil, err
				}
			}
			step.apply(host, hosts.Values()[i])
		}
	}
	return auths, nil
}

func field(v any, name string) string {
	return phpjson.ToString(phpjson.Path(v, name))
}

func optionalField(v any, name string) *string {
	value := phpjson.Path(v, name)
	if value == nil {
		return nil
	}
	return ptr(phpjson.ToString(value))
}

func ptr(s string) *string {
	return &s
}

func equalPointers(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
