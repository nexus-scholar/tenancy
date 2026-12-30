package tenancy_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
)

func TestExportVerifyAndRejectTampering(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, nil)
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "export.zip")
	if err := m.Export(ctx, "alpha", path); err != nil {
		t.Fatal(err)
	}
	manifest, err := tenancy.VerifyExport(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Format != "tenant-sqlite/v1" || manifest.TenantKey != "alpha" || manifest.Bytes <= 0 || len(manifest.SHA256) != 64 {
		t.Fatalf("manifest: %+v", manifest)
	}
	before, _ := os.ReadFile(path)
	if err = m.Export(ctx, "alpha", path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("destination overwritten")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = tenancy.VerifyExport(canceled, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("verify cancellation: %v", err)
	}
	if err = m.Export(canceled, "alpha", filepath.Join(t.TempDir(), "cancel.zip")); !errors.Is(err, context.Canceled) {
		t.Fatalf("export cancellation: %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	contents := map[string][]byte{}
	for _, f := range zr.File {
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		contents[f.Name], e = io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
	}
	tampered := append([]byte(nil), contents["database.sqlite"]...)
	tampered[len(tampered)-1] ^= 1
	cases := []struct {
		name     string
		manifest []byte
		db       []byte
		extra    string
	}{
		{"checksum", contents["manifest.json"], tampered, ""},
		{"size", contents["manifest.json"], append([]byte("x"), contents["database.sqlite"]...), ""},
		{"duplicate", contents["manifest.json"], contents["database.sqlite"], "manifest.json"},
		{"traversal", contents["manifest.json"], contents["database.sqlite"], "../evil"},
	}
	changed := manifest
	changed.TenantKey = "beta"
	raw, _ := json.Marshal(changed)
	cases = append(cases, struct {
		name     string
		manifest []byte
		db       []byte
		extra    string
	}{"identity", raw, contents["database.sqlite"], ""})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bad.zip")
			f, e := os.Create(p)
			if e != nil {
				t.Fatal(e)
			}
			z := zip.NewWriter(f)
			for _, item := range []struct {
				name string
				data []byte
			}{{"manifest.json", tc.manifest}, {"database.sqlite", tc.db}, {tc.extra, []byte("x")}} {
				if item.name == "" {
					continue
				}
				w, e := z.Create(item.name)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = w.Write(item.data); e != nil {
					t.Fatal(e)
				}
			}
			if e = z.Close(); e != nil {
				t.Fatal(e)
			}
			f.Close()
			if _, e = tenancy.VerifyExport(ctx, p); e == nil {
				t.Fatal("bad archive accepted")
			}
		})
	}
}
