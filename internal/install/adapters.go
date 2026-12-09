package install

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
)

// archiveAppendix is ArchiveDownloader's ": Extracting archive". Other dist types print nothing more.
func archiveAppendix(pkg packages.Interface) string {
	switch phpjson.Deref(pkg.Data().DistType) {
	case "zip", "tar", "gzip", "xz", "phar", "rar":
		return ": Extracting archive"
	}
	return ""
}

func distOf(pkg packages.Interface) download.Dist {
	data := pkg.Data()
	return download.Dist{
		Name: pkg.Name(), PrettyVersion: resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev), Type: phpjson.Deref(data.DistType), URL: phpjson.Deref(data.DistURL),
		URLs: data.DistURLs(), Reference: phpjson.Deref(data.DistReference), Shasum: phpjson.Deref(data.DistSha1Checksum),
		Options: transport.OptionsFrom(data.TransportOptions), Package: pkg,
	}
}

func sourceOf(pkg packages.Interface) vcs.SourcePackage {
	data := pkg.Data()
	singleUse := false
	if options := data.TransportOptions; options != nil {
		if git, ok := options.GetString("git"); ok {
			if gitOptions, ok := git.(interface{ GetString(string) (any, bool) }); ok {
				value, _ := gitOptions.GetString("single_use_clone")
				singleUse = value == true
			}
		}
	}
	return vcs.SourcePackage{
		Name: pkg.Name(), PrettyName: pkg.PrettyName(), PrettyVersion: pkg.PrettyVersion(),
		FullPrettyVersion: resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev), Dev: pkg.IsDev(),
		URLs: data.SourceURLs(), SourceURL: phpjson.Deref(data.SourceURL), Reference: phpjson.Deref(data.SourceReference),
		SingleUseClone: singleUse, NoSvnAuthCache: noSvnAuthCache(pkg),
	}
}

// noSvnAuthCache is the package's VCS repository setting svn-cache-credentials to false.
func noSvnAuthCache(pkg packages.Interface) bool {
	repo, ok := pkg.Repository().(*repository.VCS)
	if !ok {
		return false
	}
	value, set := repo.Config().GetString("svn-cache-credentials")
	return set && !phpjson.Truthy(value)
}

// showOperation reports a package operation with its appendix, such as ": Extracting archive".
func (m *Manager) showOperation(op resolve.Operation, appendix string) {
	m.IO.Emit(operationEvent(op, appendix))
}

// operationEvent is Composer's line for op and the panel row with the appendix as its note.
func operationEvent(op resolve.Operation, appendix string) ui.Event {
	row := resolve.OperationRow(op, false)
	row.Note = strings.TrimPrefix(strings.TrimPrefix(appendix, ": "), ", ")
	return ui.Event{Kind: ui.EventPackageOperation, Text: "  - " + op.Show(false) + appendix, Row: row}
}
