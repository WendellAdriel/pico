package vcs

import (
	"bytes"
	"context"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// FileAt reads file at the package's reference, as the svn repository driver reads it.
func (d *SvnDownloader) FileAt(ctx context.Context, pkg SourcePackage, file, _ string) ([]byte, error) {
	return driverFileAt(ctx, d.env, pkg, file, func(config *phpjson.Array) Driver { return NewSvnDriver(ctx, d.env, config) })
}

// FileAt reads file at the package's reference, as the hg repository driver reads it.
func (d *HgDownloader) FileAt(ctx context.Context, pkg SourcePackage, file, _ string) ([]byte, error) {
	return driverFileAt(ctx, d.env, pkg, file, func(config *phpjson.Array) Driver { return NewHgDriver(ctx, d.env, config) })
}

// FileAt reads file at the package's reference, as the fossil repository driver reads it.
func (d *FossilDownloader) FileAt(ctx context.Context, pkg SourcePackage, file, _ string) ([]byte, error) {
	return driverFileAt(ctx, d.env, pkg, file, func(config *phpjson.Array) Driver { return NewFossilDriver(ctx, d.env, config) })
}

// FileAt reads file at the package's reference, as the perforce repository driver reads it. The
// reference, such as //depot/branch@label, names the depot the driver connects to.
func (d *PerforceDownloader) FileAt(ctx context.Context, pkg SourcePackage, file, _ string) ([]byte, error) {
	depot, _, _ := strings.Cut(strings.TrimPrefix(pkg.Reference, "//"), "/")
	depot, _, _ = strings.Cut(depot, "@")
	content, err := driverFileAt(ctx, d.env, pkg, file, func(config *phpjson.Array) Driver {
		config.SetString("depot", depot)
		return NewPerforceDriver(ctx, d.env, config)
	})
	// p4 print starts with a line naming the depot file and its revision, which is not the file's.
	if header, rest, ok := bytes.Cut(content, []byte("\n")); ok && bytes.HasPrefix(header, []byte("//")) {
		content = rest
	}
	return content, err
}

// driverFileAt reads a locked source package's file through the repository driver of each source URL in
// turn, so Pico can describe a package it has not installed yet. It is nil when the file is missing.
func driverFileAt(ctx context.Context, env *Env, pkg SourcePackage, file string, newDriver func(*phpjson.Array) Driver) ([]byte, error) {
	var content *string
	err := eachURL(env, pkg, func(u string) error {
		config := phpjson.NewArray()
		config.SetString("url", u)
		driver := newDriver(config)
		defer driver.Cleanup()
		if err := driver.Initialize(ctx); err != nil {
			return err
		}
		var err error
		content, err = driver.FileContent(ctx, file, pkg.Reference)
		return err
	})
	if err != nil || content == nil {
		return nil, err
	}
	return []byte(*content), nil
}
