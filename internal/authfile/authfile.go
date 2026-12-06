// Package authfile reads and writes pico.auth.yaml, which holds a project's credentials one host at a time
// in place of the project's auth.json.
package authfile

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// FileName holds a project's credentials, one entry per host. It replaces the project's auth.json
// and is never committed.
const FileName = "pico.auth.yaml"

// CredentialKeys are Composer's auth settings that hold credentials, the ones pico.auth.yaml spells per host.
var CredentialKeys = []string{"http-basic", "bearer", "github-oauth", "gitlab-token", "gitlab-oauth", "bitbucket-oauth", "forgejo-token", "client-certificate", "custom-headers"}

// authFields is the order of a host's fields in pico.auth.yaml.
var authFields = []string{"username", "password", "bearer", "github-token", "gitlab-token", "gitlab-oauth", "bitbucket-key", "bitbucket-secret", "bitbucket-access-token", "bitbucket-access-token-expiration", "forgejo-user", "forgejo-token", "certificate", "headers"}

// pairs are the fields that only mean something together, and the Composer setting and keys they fill.
// extras are optional fields that only go with the pair, each with its key.
var pairs = []struct {
	first, second, setting, firstKey, secondKey string
	extras                                      [][2]string
}{
	{first: "username", second: "password", setting: "http-basic", firstKey: "username", secondKey: "password"},
	// Composer stores the access token it fetched for the consumer beside it (Bitbucket::storeInAuthConfig).
	{first: "bitbucket-key", second: "bitbucket-secret", setting: "bitbucket-oauth", firstKey: "consumer-key", secondKey: "consumer-secret",
		extras: [][2]string{{"bitbucket-access-token", "access-token"}, {"bitbucket-access-token-expiration", "access-token-expiration"}}},
	{first: "forgejo-user", second: "forgejo-token", setting: "forgejo-token", firstKey: "username", secondKey: "token"},
}

// single are the fields that are a Composer setting's value for the host as they are.
var single = map[string]string{"bearer": "bearer", "github-token": "github-oauth", "gitlab-token": "gitlab-token", "gitlab-oauth": "gitlab-oauth", "certificate": "client-certificate", "headers": "custom-headers"} // #nosec G101 -- field names, not credentials.

// GlobalFileName holds the global credentials in COMPOSER_HOME, in pico.auth.yaml's shape, once
// pico config --global --convert creates it. Pico writes auth.json from it.
const GlobalFileName = "auth.yaml"

// GlobalHeader starts every auth.yaml Pico writes.
const GlobalHeader = "# Global credentials. Pico writes auth.json from this file.\n"

// projectHeader starts every pico.auth.yaml Pico writes.
const projectHeader = "# Credentials for this project. Never commit this file.\n"

// Read converts pico.auth.yaml into the auth settings Composer reads from auth.json.
func Read(data []byte) (*phpjson.Array, error) {
	return ReadAs(FileName, data)
}

// ReadAs converts a credentials file in pico.auth.yaml's shape, named name in its errors, such as the
// global auth.yaml.
func ReadAs(name string, data []byte) (*phpjson.Array, error) {
	auth := phpjson.NewArray()
	root, err := yamlfile.Parse(name, data)
	if err != nil || root == nil {
		return auth, err
	}
	hosts, err := yamlfile.Mapping(name, "the file", root)
	if err != nil {
		return nil, err
	}
	for _, host := range hosts {
		fields, err := yamlfile.Mapping(name, host[0].Value, host[1])
		if err != nil {
			return nil, err
		}
		values := map[string]any{}
		for _, field := range fields {
			key := field[0].Value
			if !slices.Contains(authFields, key) {
				return nil, yamlfile.Errorf(name, field[0], "unknown credential %q", key)
			}
			if values[key], err = authValue(name, key, field[1]); err != nil {
				return nil, err
			}
		}
		for _, pair := range pairs {
			first, hasFirst := values[pair.first]
			second, hasSecond := values[pair.second]
			hasExtra := false
			for _, extra := range pair.extras {
				_, found := values[extra[0]]
				hasExtra = hasExtra || found
			}
			if hasFirst != hasSecond || hasExtra && !hasFirst {
				missing := pair.first
				if hasFirst {
					missing = pair.second
				}
				return nil, yamlfile.Errorf(name, host[0], "%s needs %s too", host[0].Value, missing)
			}
			if hasFirst {
				value := phpjson.Merge(phpjson.Pair(pair.firstKey, first), phpjson.Pair(pair.secondKey, second))
				for _, extra := range pair.extras {
					if v, found := values[extra[0]]; found {
						value.SetString(extra[1], v)
					}
				}
				setFor(auth, pair.setting, host[0].Value, value)
			}
		}
		for _, field := range authFields {
			if setting, ok := single[field]; ok && values[field] != nil {
				setFor(auth, setting, host[0].Value, values[field])
			}
		}
	}
	return auth, nil
}

func setFor(auth *phpjson.Array, setting, host string, value any) {
	hosts, ok := auth.GetString(setting)
	if !ok {
		hosts = phpjson.NewArray()
		auth.SetString(setting, hosts)
	}
	hosts.(*phpjson.Array).SetString(host, value)
}

// authValue reads one field. Credentials keep the text written, so a password of 0123 stays "0123".
func authValue(file, name string, n *yaml.Node) (any, error) {
	switch {
	case name == "headers":
		if n.Kind != yaml.SequenceNode {
			return nil, yamlfile.Errorf(file, n, "headers must be a list")
		}
		list := phpjson.NewArray()
		for _, item := range n.Content {
			text, err := credential(file, name, item)
			if err != nil {
				return nil, err
			}
			list.Append(text)
		}
		return list, nil
	case name == "bitbucket-access-token-expiration":
		// A Unix time, which Composer writes as a number.
		expiration, err := strconv.ParseInt(n.Value, 10, 64)
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" || err != nil {
			return nil, yamlfile.Errorf(file, n, "%s must be a whole number", name)
		}
		return expiration, nil
	case name == "certificate" || name == "gitlab-token" && n.Kind == yaml.MappingNode:
		fields, err := yamlfile.Mapping(file, name, n)
		if err != nil {
			return nil, err
		}
		out := phpjson.NewArray()
		for _, field := range fields {
			text, err := credential(file, field[0].Value, field[1])
			if err != nil {
				return nil, err
			}
			out.SetString(field[0].Value, text)
		}
		return out, nil
	}
	return credential(file, name, n)
}

func credential(file, name string, n *yaml.Node) (string, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() == "!!null" || n.ShortTag() == "!!bool" {
		return "", yamlfile.Errorf(file, n, "%s must be a string", name)
	}
	return n.Value, nil
}

// Write writes Composer auth settings as pico.auth.yaml, one entry per host in the order hosts appear.
func Write(auth *phpjson.Array) ([]byte, error) {
	return WriteAs(auth, projectHeader)
}

// WriteAs writes Composer auth settings in pico.auth.yaml's shape under header, a comment line.
func WriteAs(auth *phpjson.Array, header string) ([]byte, error) {
	var hosts []string
	fields := map[string]map[string]any{}
	for _, key := range auth.Keys() {
		setting := key.String()
		if !slices.Contains(CredentialKeys, setting) {
			return nil, fmt.Errorf("%s is not a credential setting", setting)
		}
		byHost, ok := auth.GetString(setting)
		list, isObject := byHost.(*phpjson.Array)
		if !ok || !isObject {
			return nil, fmt.Errorf("%s must map hosts to credentials", setting)
		}
		for _, h := range list.Keys() {
			host := h.String()
			value, _ := list.Get(h)
			if fields[host] == nil {
				hosts = append(hosts, host)
				fields[host] = map[string]any{}
			}
			if err := spread(fields[host], setting, value); err != nil {
				return nil, fmt.Errorf("%s.%s: %w", setting, host, err)
			}
		}
	}
	var b strings.Builder
	b.WriteString(header)
	for _, host := range hosts {
		entry := phpjson.Value{Kind: '{'}
		for _, name := range authFields {
			if value, ok := fields[host][name]; ok {
				v, err := phpjson.Parse([]byte(phpjson.MustEncode(value, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)))
				if err != nil {
					return nil, err
				}
				entry.Keys, entry.Values = append(entry.Keys, name), append(entry.Values, v)
			}
		}
		yamlfile.WriteEntry(&b, "", host, entry)
	}
	return []byte(b.String()), nil
}

// spread writes one Composer setting's value for a host into that host's pico.auth.yaml fields.
func spread(fields map[string]any, setting string, value any) error {
	for _, pair := range pairs {
		if pair.setting != setting {
			continue
		}
		object, ok := value.(*phpjson.Array)
		first, hasFirst := pathString(object, pair.firstKey)
		second, hasSecond := pathString(object, pair.secondKey)
		keys := 2
		for _, extra := range pair.extras {
			if v, found := pathValue(object, extra[1]); found {
				fields[extra[0]] = v
				keys++
			}
		}
		if !ok || !hasFirst || !hasSecond || object.Len() != keys {
			return fmt.Errorf("must hold %s and %s", pair.firstKey, pair.secondKey)
		}
		fields[pair.first], fields[pair.second] = first, second
		return nil
	}
	for name, s := range single {
		if s == setting {
			fields[name] = value
		}
	}
	return nil
}

func pathValue(object *phpjson.Array, key string) (any, bool) {
	if object == nil {
		return nil, false
	}
	return object.GetString(key)
}

func pathString(object *phpjson.Array, key string) (string, bool) {
	if object == nil {
		return "", false
	}
	v, ok := object.GetString(key)
	s, isString := v.(string)
	return s, ok && isString
}
