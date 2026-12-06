package globalconfig

import (
	"errors"
	"fmt"
	"slices"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// AuthFileName is the global credentials file beside auth.json.
const AuthFileName = authfile.GlobalFileName

// AuthToYAML converts auth.json to auth.yaml, one entry per host. The empty objects Composer writes for
// each credential setting hold nothing, so they are left out.
func AuthToYAML(authJSON []byte) ([]byte, error) {
	decoded, err := phpjson.Decode(authJSON, true)
	if err != nil {
		return nil, fmt.Errorf("auth.json: %w", err)
	}
	all, ok := decoded.(*phpjson.Array)
	if !ok {
		return nil, errors.New("auth.json must hold a JSON object")
	}
	auth := phpjson.NewArray()
	for _, key := range all.Keys() {
		value, _ := all.Get(key)
		if hosts, isObject := value.(*phpjson.Array); isObject && hosts.Len() == 0 {
			continue
		}
		auth.SetString(key.String(), value)
	}
	yaml, err := authfile.WriteAs(auth, authfile.GlobalHeader)
	if err != nil {
		return nil, fmt.Errorf("auth.json: %w", err)
	}
	back, err := AuthToJSON(yaml)
	if err != nil {
		return nil, fmt.Errorf("auth.json cannot be written as auth.yaml: %w", err)
	}
	if !sameAuth(authJSON, back) {
		return nil, errors.New("auth.json cannot be written as auth.yaml: converting back gives different data")
	}
	return yaml, nil
}

// AuthToJSON converts auth.yaml to the auth.json Composer reads.
func AuthToJSON(authYAML []byte) ([]byte, error) {
	auth, err := authfile.ReadAs(AuthFileName, authYAML)
	if err != nil {
		return nil, err
	}
	return authfile.Export(auth), nil
}

// sameAuth reports whether two auth.json files hold the same credentials: data that differs only by
// empty credential settings, key order or formatting is the same.
func sameAuth(a, b []byte) bool {
	va, errA := phpjson.Parse(a)
	vb, errB := phpjson.Parse(b)
	return errA == nil && errB == nil && manifest.SameData(withoutEmpty(va), withoutEmpty(vb))
}

// authWithJSONOnly is generated plus what only current holds, for an auth.json Pico has no record of: a
// token Composer fetched for a host auth.yaml lacks is kept, and auth.yaml wins for the hosts both hold.
func authWithJSONOnly(generated, current []byte) []byte {
	out, errOut := phpjson.Parse(generated)
	extra, errExtra := phpjson.Parse(current)
	if errOut != nil || errExtra != nil || out.Kind != '{' || extra.Kind != '{' {
		return generated
	}
	for i, setting := range extra.Keys {
		hosts := extra.Values[i]
		j := slices.Index(out.Keys, setting)
		if j < 0 {
			out.Keys, out.Values = append(out.Keys, setting), append(out.Values, hosts)
			continue
		}
		known := &out.Values[j]
		if known.Kind != '{' || hosts.Kind != '{' {
			continue
		}
		for k, host := range hosts.Keys {
			if !slices.Contains(known.Keys, host) {
				known.Keys, known.Values = append(known.Keys, host), append(known.Values, hosts.Values[k])
			}
		}
	}
	return append(phpjson.EncodePretty(out), '\n')
}

func withoutEmpty(v phpjson.Value) phpjson.Value {
	if v.Kind != '{' {
		return v
	}
	out := phpjson.Value{Kind: '{'}
	for i, key := range v.Keys {
		if value := v.Values[i]; (value.Kind == '{' || value.Kind == '[') && len(value.Values) == 0 {
			continue
		}
		out.Keys, out.Values = append(out.Keys, key), append(out.Values, v.Values[i])
	}
	return out
}
