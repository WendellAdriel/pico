package packages

import (
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
)

// Dump is Composer's ArrayDumper: the package as the lock file and installed.json store it.
func Dump(pkg Interface) *phpjson.Array {
	p := pkg.Data()
	data := phpjson.NewArray()
	data.SetString("name", pkg.PrettyName())
	data.SetString("version", pkg.PrettyVersion())
	data.SetString("version_normalized", pkg.Version())
	if dir := p.CleanTargetDir(); dir != nil {
		data.SetString("target-dir", *dir)
	}

	if p.SourceType != nil {
		source := phpjson.NewArray()
		source.SetString("type", *p.SourceType)
		source.SetString("url", phpjson.Nullable(p.SourceURL))
		if p.SourceReference != nil {
			source.SetString("reference", *p.SourceReference)
		}
		if phpjson.Truthy(p.SourceMirrors) {
			source.SetString("mirrors", p.SourceMirrors)
		}
		data.SetString("source", source)
	}
	if p.DistType != nil {
		dist := phpjson.NewArray()
		dist.SetString("type", *p.DistType)
		dist.SetString("url", phpjson.Nullable(p.DistURL))
		if p.DistReference != nil {
			dist.SetString("reference", *p.DistReference)
		}
		if p.DistSha1Checksum != nil {
			dist.SetString("shasum", *p.DistSha1Checksum)
		}
		if phpjson.Truthy(p.DistMirrors) {
			dist.SetString("mirrors", p.DistMirrors)
		}
		data.SetString("dist", dist)
	}

	for _, kind := range LinkKinds {
		links := pkg.Links(kind.Type)
		if len(links) == 0 {
			continue
		}
		section := phpjson.NewArray()
		for _, link := range links {
			section.SetString(link.Target, link.PrettyConstraint)
		}
		data.SetString(kind.Section, phpsort.KSort(section))
	}
	if p.Suggests.Len() > 0 {
		data.SetString("suggest", phpsort.KSort(p.Suggests))
	}
	if p.ReleaseDate != nil {
		data.SetString("time", FormatDate(*p.ReleaseDate))
	}
	if p.PublishedDate != nil {
		data.SetString("published-time", FormatDate(*p.PublishedDate))
	}
	if p.IsDefaultBranch {
		data.SetString("default-branch", true)
	}

	setValue(data, "bin", p.Binaries)
	data.SetString("type", p.PackageType())
	setValue(data, "extra", p.Extra)
	setValue(data, "installation-source", p.InstallationSource)
	setValue(data, "autoload", p.Autoload)
	setValue(data, "autoload-dev", p.DevAutoload)
	setValue(data, "notification-url", p.NotificationURL)
	setValue(data, "include-path", p.IncludePaths)
	setValue(data, "php-ext", p.PhpExt)

	if p.Kind == KindPackage {
		return withTransportOptions(data, p)
	}
	if p.ArchiveName != nil && phpjson.Truthy(*p.ArchiveName) || p.ArchiveExcludes.Len() > 0 {
		archive := phpjson.NewArray()
		if p.ArchiveName != nil && phpjson.Truthy(*p.ArchiveName) {
			archive.SetString("name", *p.ArchiveName)
		}
		if p.ArchiveExcludes.Len() > 0 {
			archive.SetString("exclude", p.ArchiveExcludes)
		}
		data.SetString("archive", archive)
	}
	setValue(data, "scripts", p.Scripts)
	setValue(data, "license", p.License)
	setValue(data, "authors", p.Authors)
	setValue(data, "description", p.Description)
	setValue(data, "homepage", p.Homepage)
	if p.Keywords.Len() > 0 {
		data.SetString("keywords", phpsort.Sort(p.Keywords))
	}
	setValue(data, "repositories", p.Repositories)
	setValue(data, "support", p.Support)
	setValue(data, "funding", p.Funding)
	if p.IsAbandoned() {
		replacement, ok := p.ReplacementPackage()
		if ok && phpjson.Truthy(replacement) {
			data.SetString("abandoned", replacement)
		} else {
			data.SetString("abandoned", true)
		}
	}
	if p.Kind == KindRoot && p.MinimumStability != "" {
		data.SetString("minimum-stability", p.MinimumStability)
	}
	return withTransportOptions(data, p)
}

func withTransportOptions(data *phpjson.Array, p *Package) *phpjson.Array {
	if p.TransportOptions.Len() > 0 {
		data.SetString("transport-options", p.TransportOptions)
	}
	return data
}

// setValue is ArrayDumper::dumpValues for one key: null and empty arrays are left out.
func setValue[T any](data *phpjson.Array, key string, value T) {
	var v any = value
	switch v := v.(type) {
	case *string:
		if v != nil {
			data.SetString(key, *v)
		}
		return
	case *phpjson.Array:
		if v.Len() > 0 {
			data.SetString(key, v)
		}
		return
	case nil:
		return
	}
	data.SetString(key, v)
}
