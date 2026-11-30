package packages

import "github.com/WendellAdriel/pico/internal/phpjson"

// Homepage is a complete package's homepage, or nil.
func Homepage(pkg Interface) *string {
	if pkg.Data().Kind == KindPackage {
		return nil
	}
	return pkg.Data().Homepage
}

// ViewSourceURL is PackageInfo::getViewSourceUrl: the support source of a complete package when set, or
// else the source URL.
func ViewSourceURL(pkg Interface) *string {
	data := pkg.Data()
	if data.Kind != KindPackage && data.Support != nil {
		if source, ok := data.Support.GetString("source"); ok && source != nil && source != "" {
			url := phpjson.ToString(source)
			return &url
		}
	}
	return data.SourceURL
}

// ViewSourceOrHomepageURL is PackageInfo::getViewSourceOrHomepageUrl: nil when neither is set or the URL
// is empty.
func ViewSourceOrHomepageURL(pkg Interface) *string {
	url := ViewSourceURL(pkg)
	if url == nil {
		url = Homepage(pkg)
	}
	if url != nil && *url == "" {
		return nil
	}
	return url
}
