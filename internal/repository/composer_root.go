package repository

import (
	"errors"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
)

func (r *Composer) initialize() error {
	data, err := r.loadRootServerFile(nil)
	if err != nil {
		return err
	}
	if data == nil {
		return errors.New("loadRootServerFile should not return true during initialization")
	}
	versions, err := r.loadIncludes(data)
	if err != nil {
		return err
	}
	pkgs, err := r.createPackages(versions, "root file ("+transport.Sanitize(r.packagesJSONURL())+")")
	if err != nil {
		return err
	}
	for _, pkg := range pkgs {
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	return nil
}

func (r *Composer) packagesJSONURL() string {
	if bits := phpurl.Parse(strings.ReplaceAll(r.url, `\`, "/")); bits != nil && bits.Path != nil && strings.Contains(*bits.Path, ".json") {
		return r.url
	}
	return r.url + "/packages.json"
}

// loadRootServerFile loads packages.json once, from the cache when it is younger than maxAge seconds
// or unchanged on the server. It returns nil once inline packages consumed the data.
func (r *Composer) loadRootServerFile(maxAge *int) (*phpjson.Array, error) {
	if r.rootLoaded {
		return r.rootData, nil
	}
	var data *phpjson.Array
	if contents, ok := r.cache.Read("packages.json"); ok && len(contents) > 0 && string(contents) != "0" {
		cached := decodeArray(contents)
		if age, ok := r.cache.Age("packages.json"); maxAge != nil && ok && age <= time.Duration(*maxAge)*time.Second {
			data = cached
		} else if lastModified, ok := cached.Value("last-modified").(string); ok {
			fresh, response, err := r.fetchFileIfLastModified(r.packagesJSONURL(), "packages.json", lastModified)
			if err != nil {
				return nil, err
			}
			data = response
			if fresh {
				data = cached
			}
		}
	}
	if data == nil {
		var err error
		if data, err = r.fetchFile(r.packagesJSONURL(), "packages.json", "", true); err != nil {
			return nil, err
		}
	}
	if err := r.readRootData(data); err != nil {
		return nil, err
	}
	r.rootLoaded, r.rootData = true, data
	return data, nil
}

func (r *Composer) readRootData(data *phpjson.Array) error {
	canonical := func(key string) (string, bool, error) {
		value := data.Value(key)
		if !phpjson.Truthy(value) {
			return "", false, nil
		}
		url, err := r.canonicalizeURL(phpjson.ToString(value))
		return url, err == nil, err
	}
	for _, key := range []string{"notify-batch", "notify"} {
		url, ok, err := canonical(key)
		if err != nil {
			return err
		}
		if ok {
			r.notifyURL = &url
			break
		}
	}
	if url, ok, err := canonical("search"); err != nil {
		return err
	} else if ok {
		r.searchURL = url
	}
	if mirrors, ok := data.Value("mirrors").(*phpjson.Array); ok && phpjson.Truthy(mirrors) {
		if err := r.readMirrors(mirrors); err != nil {
			return err
		}
	}
	if url, ok, err := canonical("providers-lazy-url"); err != nil {
		return err
	} else if ok {
		r.lazyURL, r.hasProviders = url, true
		r.hasPartialPackages = isNonEmptyArray(data.Value("packages"))
	}
	if url, ok, err := canonical("metadata-url"); err != nil {
		return err
	} else if ok {
		r.lazyURL, r.providersURL, r.hasProviders = url, "", false
		r.hasPartialPackages = isNonEmptyArray(data.Value("packages"))
		r.allowSSLDowngrade = false
		if available := data.Value("available-packages"); phpjson.Truthy(available) {
			r.availablePackages = map[string]bool{}
			r.availableNames = nil
			for _, name := range stringList(available) {
				name = phpjson.Lower(name)
				if !r.availablePackages[name] {
					r.availableNames = append(r.availableNames, name)
				}
				r.availablePackages[name] = true
			}
			r.hasAvailableList = true
		}
		if patterns := data.Value("available-package-patterns"); phpjson.Truthy(patterns) {
			for _, pattern := range stringList(patterns) {
				r.availablePatterns = append(r.availablePatterns, packages.NameToRegexp(pattern))
			}
			r.hasAvailableList = true
		}
		data.DeleteString("providers-url")
		data.DeleteString("providers")
		data.DeleteString("providers-includes")
		if err := r.readPolicyRootData(data); err != nil {
			return err
		}
	}
	if r.allowSSLDowngrade {
		r.url = strings.ReplaceAll(r.url, "https://", "http://")
		r.baseURL = strings.ReplaceAll(r.baseURL, "https://", "http://")
	}
	if url, ok, err := canonical("providers-url"); err != nil {
		return err
	} else if ok {
		r.providersURL, r.hasProviders = url, true
	}
	if url, ok, err := canonical("list"); err != nil {
		return err
	} else if ok {
		r.listURL = url
	}
	if phpjson.Truthy(data.Value("providers")) || phpjson.Truthy(data.Value("providers-includes")) {
		r.hasProviders = true
	}
	if url, ok, err := canonical("providers-api"); err != nil {
		return err
	} else if ok {
		r.providersAPI = url
	}
	return nil
}

func (r *Composer) readMirrors(mirrors *phpjson.Array) error {
	mirror := func(url string, preferred bool) *phpjson.Array {
		m := phpjson.NewObject()
		m.SetString("url", url)
		m.SetString("preferred", preferred)
		return m
	}
	for _, value := range mirrors.Values() {
		m := asArray(value)
		preferred := phpjson.Truthy(m.Value("preferred"))
		for _, kind := range []string{"git", "hg"} {
			if url := m.Value(kind + "-url"); phpjson.Truthy(url) {
				if r.sourceMirrors == nil {
					r.sourceMirrors = map[string]*phpjson.Array{}
				}
				if r.sourceMirrors[kind] == nil {
					r.sourceMirrors[kind] = phpjson.NewArray()
				}
				r.sourceMirrors[kind].Append(mirror(phpjson.ToString(url), preferred))
			}
		}
		if url := m.Value("dist-url"); phpjson.Truthy(url) {
			canonical, err := r.canonicalizeURL(phpjson.ToString(url))
			if err != nil {
				return err
			}
			if r.distMirrors == nil {
				r.distMirrors = phpjson.NewArray()
			}
			r.distMirrors.Append(mirror(canonical, preferred))
		}
	}
	return nil
}

var urlOrigin = lazyregexp.New(`^[^:]+://[^/]*`)

// canonicalizeURL resolves a root-relative URL against the repository's origin.
func (r *Composer) canonicalizeURL(url string) (string, error) {
	if url == "" {
		return "", errors.New("Expected a string with a value and not an empty string")
	}
	if strings.HasPrefix(url, "/") {
		if origin := urlOrigin.FindString(r.url); origin != "" {
			return origin + url, nil
		}
		return r.url, nil
	}
	return url, nil
}
