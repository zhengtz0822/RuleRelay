package web

import (
	"embed"
	"io/fs"
)

//go:embed publicbuild
var assets embed.FS

func Site() (fs.FS, error) {
	site, err := fs.Sub(assets, "publicbuild/site")
	if err != nil {
		return nil, err
	}
	_, err = fs.Stat(site, "index.html")
	return site, err
}
