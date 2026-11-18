package vcs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
)

// Driver is VcsDriverInterface: what a repository host or VCS tells about its branches, tags and
// the composer.json at each.
type Driver interface {
	Initialize(ctx context.Context) error
	ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error)
	FileContent(ctx context.Context, file, identifier string) (*string, error)
	ChangeDate(ctx context.Context, identifier string) (*time.Time, error)
	RootIdentifier(ctx context.Context) (string, error)
	Branches(ctx context.Context) (*Refs, error)
	Tags(ctx context.Context) (*Refs, error)
	Dist(ctx context.Context, identifier string) (*phpjson.Array, error)
	Source(identifier string) *phpjson.Array
	URL() string
	HasComposerFile(ctx context.Context, identifier string) (bool, error)
	Cleanup()
}

// Refs is an ordered name-to-identifier map, as the PHP arrays drivers return.
type Refs struct {
	names []string
	ids   map[string]string
}

// Set adds a ref, or changes the identifier of one already listed in place.
func (r *Refs) Set(name, id string) {
	if r.ids == nil {
		r.ids = map[string]string{}
	}
	if _, ok := r.ids[name]; !ok {
		r.names = append(r.names, name)
	}
	r.ids[name] = id
}

// Names lists the refs in order.
func (r *Refs) Names() []string { return r.names }

// Get returns a ref's identifier.
func (r *Refs) Get(name string) (string, bool) {
	id, ok := r.ids[name]
	return id, ok
}

// Len is the number of refs.
func (r *Refs) Len() int { return len(r.names) }

// base is VcsDriver: the configuration every driver keeps, and composer.json reading with a cache
// keyed by commit.
type base struct {
	env        *Env
	url        string
	originURL  string
	repoConfig *phpjson.Array
	cache      *cache.Cache
	infoCache  map[string]*phpjson.Array
	// self is the concrete driver, whose FileContent and ChangeDate the shared code calls.
	self Driver
}

func newBase(env *Env, repoConfig *phpjson.Array) base {
	repoConfig = repoConfig.Clone()
	rawURL := phpjson.ToString(get(repoConfig, "url"))
	if IsLocalPath(rawURL) {
		rawURL = PlatformPath(rawURL)
		repoConfig.SetString("url", rawURL)
	}
	return base{env: env, url: rawURL, originURL: rawURL, repoConfig: repoConfig, infoCache: map[string]*phpjson.Array{}}
}

func get(a *phpjson.Array, key string) any {
	if a == nil {
		return nil
	}
	v, _ := a.GetString(key)
	return v
}

var (
	localPath = lazyregexp.New(`(?i)^(file://|/|/?[a-z]:[\\/]|\.\.[\\/]|[a-z0-9_.-]+[\\/])`)
	commitSHA = lazyregexp.New(`^[a-fA-F0-9]{40}$`)
)

// IsLocalPath is Filesystem::isLocalPath.
func IsLocalPath(path string) bool { return matchFold(localPath, path) }

// PlatformPath is Filesystem::getPlatformPath: a file:// URL as a path.
func PlatformPath(path string) string {
	if len(path) >= 7 && strings.EqualFold(path[:7], "file://") {
		return path[7:]
	}
	return path
}

// URL is the repository URL the driver reads.
func (d *base) URL() string { return d.url }

// Cleanup releases nothing by default.
func (d *base) Cleanup() {}

func (d *base) shouldCache(identifier string) bool {
	return d.cache != nil && commitSHA.MatchString(identifier)
}

// ComposerInformation is getComposerInformation: the composer.json at identifier, nil when there is
// none, cached by commit.
func (d *base) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if info, ok := d.infoCache[identifier]; ok {
		return info, nil
	}
	info, err := d.cachedComposerInformation(ctx, identifier)
	if err != nil {
		return nil, err
	}
	d.infoCache[identifier] = info
	return info, nil
}

// cachedComposerInformation reads the composer.json at identifier through the commit cache.
func (d *base) cachedComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if d.shouldCache(identifier) {
		if res, ok := d.cache.Read(identifier); ok && phpjson.Truthy(string(res)) {
			parsed, err := jsonfile.ParseJSON(string(res), "")
			if err != nil {
				return nil, err
			}
			info, _ := parsed.(*phpjson.Array)
			return info, nil
		}
	}
	info, err := d.baseComposerInformation(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if d.shouldCache(identifier) {
		encoded := "null"
		if info != nil {
			encoded = phpjson.MustEncode(info, phpjson.UnescapedUnicode|phpjson.UnescapedSlashes)
		}
		d.cache.Write(identifier, []byte(encoded))
	}
	return info, nil
}

// contents is VcsDriver::getContents: a GET with the repository's transport options.
func (d *base) contents(ctx context.Context, rawURL string) (*transport.Response, error) {
	options, _ := get(d.repoConfig, "options").(*phpjson.Array)
	return d.env.Downloader.Get(ctx, rawURL, transport.OptionsFrom(options))
}

func (d *base) baseComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	content, err := d.self.FileContent(ctx, "composer.json", identifier)
	if err != nil {
		return nil, err
	}
	if content == nil || !phpjson.Truthy(*content) {
		return nil, nil
	}
	parsed, err := jsonfile.ParseJSON(*content, identifier+":composer.json")
	if err != nil {
		return nil, err
	}
	composer, ok := parsed.(*phpjson.Array)
	if !ok || composer.Len() == 0 {
		return nil, nil
	}
	if !phpjson.Truthy(get(composer, "time")) {
		date, err := d.self.ChangeDate(ctx, identifier)
		if err != nil {
			return nil, err
		}
		if date != nil {
			composer.SetString("time", date.Format("2006-01-02T15:04:05-07:00"))
		}
	}
	return composer, nil
}

// HasComposerFile reports whether identifier has a composer.json; transport failures count as none.
func (d *base) HasComposerFile(ctx context.Context, identifier string) (bool, error) {
	info, err := d.self.ComposerInformation(ctx, identifier)
	if err != nil {
		if transportErr := (*transport.TransportError)(nil); errors.As(err, &transportErr) {
			return false, nil
		}
		return false, err
	}
	return info != nil, nil
}
