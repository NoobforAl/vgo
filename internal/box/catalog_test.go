package box_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/box"
)

// entry is one provider of a catalog, served from url.
func entry(url, provider, arch string, isDefault *bool) map[string]any {
	m := map[string]any{"name": provider, "url": url}
	if arch != "" {
		m["architecture"] = arch
	}
	if isDefault != nil {
		m["default_architecture"] = *isDefault
	}
	return m
}

func document(t *testing.T, versions map[string][]map[string]any) []byte {
	t.Helper()
	var list []any
	for v, providers := range versions {
		list = append(list, map[string]any{"version": v, "providers": providers})
	}
	data, err := json.Marshal(map[string]any{"name": "cat", "versions": list})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCatalogChoice(t *testing.T) {
	yes, no := true, false
	base := newEnv(t)
	boxData := func(provider string) []byte {
		return []byte(readFile(t, base.boxFile(provider+".box", []member{file("metadata.json", `{"provider":"`+provider+`"}`)})))
	}
	files := map[string][]byte{"/virtualbox": boxData("virtualbox"), "/hyperv": boxData("hyperv")}
	server := serve(t, files)
	vb := func(arch string, def *bool) map[string]any {
		return entry(server.URL+"/virtualbox", "virtualbox", arch, def)
	}
	hv := func(arch string, def *bool) map[string]any { return entry(server.URL+"/hyperv", "hyperv", arch, def) }

	versions := map[string][]map[string]any{
		"0.9":        {vb("", nil)},
		"1.0":        {vb("amd64", &yes), vb("arm64", &no)},
		"1.2.0":      {vb("arm64", &yes)},
		"1.10.0":     {vb("unknown", &yes), vb("arm64", &no)},
		"2.0.0":      {hv("amd64", &yes), vb("amd64", &yes)},
		"2.1.0.beta": {vb("s390x", &yes)},
	}
	files["/cat.json"] = document(t, versions)
	tests := []struct {
		name      string
		req       box.AddRequest
		choose    string
		version   string
		provider  string
		arch      string
		wantError error
	}{
		{name: "newest, one provider asked", req: box.AddRequest{Providers: []string{"virtualbox"}}, version: "2.0.0", provider: "virtualbox", arch: "amd64"},
		{name: "first of the asked providers", req: box.AddRequest{Providers: []string{"docker", "hyperv", "virtualbox"}}, version: "2.0.0", provider: "hyperv", arch: "amd64"},
		{name: "several providers, no choice", wantError: box.ErrProviderRequired},
		{name: "several providers, chosen", choose: "hyperv", version: "2.0.0", provider: "hyperv", arch: "amd64"},
		{name: "several providers, wrong choice", choose: "docker", wantError: box.ErrProviderRequired},
		{name: "unknown default is stored without architecture", req: box.AddRequest{Version: "< 2"}, version: "1.10.0", provider: "virtualbox", arch: ""},
		{name: "explicit architecture", req: box.AddRequest{Architecture: "arm64"}, version: "1.10.0", provider: "virtualbox", arch: "arm64"},
		{name: "pessimistic constraint", req: box.AddRequest{Version: "~> 1.0, < 1.10"}, version: "1.0", provider: "virtualbox", arch: "amd64"},
		{name: "old catalog entry", req: box.AddRequest{Version: "0.9"}, version: "0.9", provider: "virtualbox", arch: ""},
		{name: "no architecture asked takes the default", req: box.AddRequest{Architecture: box.ArchNone, Version: "1.2.0"}, version: "1.2.0", provider: "virtualbox", arch: "arm64"},
		{name: "host has no file in this version", req: box.AddRequest{Version: "1.2.0"}, wantError: box.ErrAddNoMatchingVersion},
		{name: "no such version", req: box.AddRequest{Version: ">= 3"}, wantError: box.ErrAddNoMatchingVersion},
		{name: "no such provider", req: box.AddRequest{Providers: []string{"docker"}}, wantError: box.ErrAddNoMatchingProvider},
		{name: "no such version of the provider", req: box.AddRequest{Providers: []string{"virtualbox"}, Version: ">= 3"}, wantError: box.ErrAddNoMatchingProviderVersion},
		{name: "architecture of another provider", req: box.AddRequest{Providers: []string{"hyperv"}, Architecture: "arm64"}, wantError: box.ErrAddNoMatchingArchitecture},
		{name: "no provider has the architecture", req: box.AddRequest{Providers: []string{"virtualbox"}, Architecture: "mips"}, wantError: box.ErrAddNoArchitectureSupport},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			req := tt.req
			req.Sources = []string{server.URL + "/cat.json"}
			if tt.choose != "" {
				req.Choose = func(context.Context, []string) (string, error) { return tt.choose, nil }
			}
			b, err := e.add(req)
			if tt.wantError != nil {
				if !errors.Is(err, tt.wantError) {
					t.Fatalf("Add = %v, want %v", err, tt.wantError)
				}
				e.assertEmptyStore()
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b.Name != "cat" || b.Version != tt.version || b.Provider != tt.provider || b.Architecture != tt.arch {
				t.Errorf("Add = %s %s %q, want %s %s %q", b.Version, b.Provider, b.Architecture, tt.version, tt.provider, tt.arch)
			}
		})
	}
}

func TestBadCatalogs(t *testing.T) {
	for name, tt := range map[string]struct {
		data string
		want error
	}{
		"not JSON":       {"{nope", box.ErrMetadataMalformed},
		"no name":        {`{"versions":[]}`, box.ErrMetadataMalformed},
		"bad version":    {`{"name":"n","versions":[{"version":"../1"}]}`, box.ErrMetadataMalformedVersion},
		"no version":     {`{"name":"n","versions":[{}]}`, box.ErrMetadataMalformedVersion},
		"bad name":       {`{"name":"..","versions":[]}`, box.ErrInvalidName},
		"no url":         {`{"name":"n","versions":[{"version":"1","providers":[{"name":"virtualbox"}]}]}`, box.ErrMetadataMalformed},
		"bad provider":   {`{"name":"n","versions":[{"version":"1","providers":[{"name":"..","url":"x"}]}]}`, box.ErrInvalidName},
		"bad arch":       {`{"name":"n","versions":[{"version":"1","providers":[{"name":"v","url":"x","architecture":".."}]}]}`, box.ErrInvalidName},
		"checksum type":  {`{"name":"n","versions":[{"version":"1","providers":[{"name":"v","url":"x","checksum":"ab"}]}]}`, box.ErrChecksumInvalidType},
		"nothing to add": {`{"name":"n"}`, box.ErrAddNoMatchingVersion},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			path := e.write("c.json", []byte(tt.data))
			if _, err := e.add(box.AddRequest{Sources: []string{path}}); !errors.Is(err, tt.want) {
				t.Errorf("Add = %v, want %v", err, tt.want)
			}
			e.assertEmptyStore()
		})
	}
}

func FuzzParseCatalog(f *testing.F) {
	f.Add([]byte(`{"name":"n","versions":[{"version":"1.0-rc1","providers":[{"name":"v","url":"u"}]}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := box.ParseCatalog(data)
		if (err == nil) == (c == nil) {
			t.Errorf("catalog %v with error %v", c, err)
		}
	})
}

func TestCheckUpdate(t *testing.T) {
	yes := true
	e := newEnv(t)
	data := []byte(readFile(t, e.boxFile("x.box", plainBox())))
	files := map[string][]byte{"/x.box": data}
	server := serve(t, files)
	url := server.URL + "/x.box"
	files["/cat.json"] = document(t, map[string][]map[string]any{"1.0": {entry(url, "virtualbox", "amd64", &yes)}})
	b := e.mustAdd(box.AddRequest{Sources: []string{server.URL + "/cat.json"}})
	check := func(req box.UpdateRequest) box.Update {
		t.Helper()
		req.Box = b
		u, err := e.store.CheckUpdate(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if u := check(box.UpdateRequest{}); u.Available || u.Name != "cat" {
		t.Errorf("same version: %+v", u)
	}

	files["/cat.json"] = document(t, map[string][]map[string]any{
		"1.0": {entry(url, "virtualbox", "amd64", &yes)},
		"1.5": {entry(url, "virtualbox", "amd64", &yes)},
		"2.0": {entry(url, "virtualbox", "amd64", &yes)},
		"3.0": {entry(url, "hyperv", "amd64", &yes)},
		"4.0": {entry(url, "virtualbox", "arm64", &yes)},
	})
	if u := check(box.UpdateRequest{}); !u.Available || u.Version != "2.0" || u.Provider.Architecture != "amd64" {
		t.Errorf("newer: %+v", u)
	}
	if u := check(box.UpdateRequest{Constraints: "~> 1.0"}); !u.Available || u.Version != "1.5" {
		t.Errorf("constrained: %+v", u)
	}

	if u := check(box.UpdateRequest{Automatic: true}); u.Skipped || !u.Available {
		t.Errorf("first automatic check: %+v", u)
	}
	before := e.fetcher.count()
	if u := check(box.UpdateRequest{Automatic: true}); !u.Skipped || e.fetcher.count() != before {
		t.Errorf("second automatic check: %+v", u)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(b.Dir, "box_update_check"), old, old); err != nil {
		t.Fatal(err)
	}
	if u := check(box.UpdateRequest{Automatic: true}); u.Skipped {
		t.Errorf("after an hour: %+v", u)
	}
	assertVerified(t, e.store, b)

	delete(files, "/cat.json")
	_, err := e.store.CheckUpdate(context.Background(), box.UpdateRequest{Box: b})
	if !errors.Is(err, box.ErrMetadataDownload) {
		t.Errorf("catalog gone: %v", err)
	}
	direct := e.mustAdd(box.AddRequest{Name: "direct", Sources: []string{url}})
	_, err = e.store.CheckUpdate(context.Background(), box.UpdateRequest{Box: direct})
	if !errors.Is(err, box.ErrUpdateNoMetadata) {
		t.Errorf("direct box: %v", err)
	}

	// A catalog in a file works too.
	local := e.install("local", "1", "virtualbox", "amd64")
	u, err := e.store.CheckUpdate(context.Background(), box.UpdateRequest{Box: local})
	if err != nil || u.Available {
		t.Errorf("local catalog: %+v, %v", u, err)
	}
}
