package tenancy

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const exportFormat = "tenant-sqlite/v1"
const maxExportDatabaseBytes int64 = 1 << 30
const maxExportArchiveBytes int64 = maxExportDatabaseBytes + (1 << 20)
const maxExportManifestBytes int64 = 65536

// ExportManifest describes the database contained in a tenant-sqlite/v1 archive.
type ExportManifest struct {
	Format    string `json:"format"`
	TenantKey string `json:"tenant_key"`
	SHA256    string `json:"sha256"`
	Bytes     int64  `json:"bytes"`
}

// Export publishes a consistent tenant snapshot as an interoperable ZIP. It
// never replaces destination and requires hard-link support in that directory.
func (m *Manager) Export(ctx context.Context, id, destination string) error {
	err := m.export(ctx, id, destination)
	m.emit(id, "export", err)
	return err
}

func (m *Manager) export(ctx context.Context, id, destination string) error {
	if m.cfg.External != nil {
		return ErrExternalOperation
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".export-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	dbPath := filepath.Join(dir, "database.sqlite")
	if err = m.snapshot(ctx, id, dbPath); err != nil {
		return err
	}
	db, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	stat, err := db.Stat()
	if err != nil {
		return err
	}
	if stat.Size() <= 0 || stat.Size() > maxExportDatabaseBytes {
		return errors.New("export database exceeds size limit")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, &recoveryContextReader{ctx: ctx, r: db}); err != nil {
		return err
	}
	manifest := ExportManifest{exportFormat, id, hex.EncodeToString(hash.Sum(nil)), stat.Size()}
	if _, err = db.Seek(0, io.SeekStart); err != nil {
		return err
	}
	archive := filepath.Join(dir, "export.zip")
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	entry, err := zw.Create("manifest.json")
	if err == nil {
		err = json.NewEncoder(entry).Encode(manifest)
	}
	if err == nil {
		entry, err = zw.Create("database.sqlite")
	}
	if err == nil {
		_, err = io.Copy(entry, &recoveryContextReader{ctx: ctx, r: db})
	}
	err = errors.Join(err, zw.Close(), out.Sync(), out.Close())
	if err != nil {
		return err
	}
	if err = withExport(ctx, archive, func(_ ExportManifest, _ string) error { return nil }); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Link(archive, destination); err != nil {
		return fmt.Errorf("publish export: %w", err)
	}
	return nil
}

// VerifyExport checks archive layout, checksum, SQLite integrity and any Go
// tenant identity. A checksum does not authenticate an untrusted archive.
func VerifyExport(ctx context.Context, source string) (ExportManifest, error) {
	var result ExportManifest
	err := withExport(ctx, source, func(m ExportManifest, _ string) error { result = m; return nil })
	if err != nil {
		return ExportManifest{}, err
	}
	return result, nil
}

// withExport supplies a private verified database copy only for the callback's duration.
func withExport(ctx context.Context, source string, fn func(ExportManifest, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := regularRecoveryFile(source); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "tenant-export-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	staged := filepath.Join(dir, "archive.zip")
	out, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		in.Close()
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(&recoveryContextReader{ctx: ctx, r: in}, maxExportArchiveBytes+1))
	err = errors.Join(copyErr, in.Close(), out.Close())
	if err != nil {
		return err
	}
	if n > maxExportArchiveBytes {
		return errors.New("export archive exceeds size limit")
	}
	zr, err := zip.OpenReader(staged)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) != 2 {
		return errors.New("unexpected export archive contents")
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		if (f.Name != "manifest.json" && f.Name != "database.sqlite") || entries[f.Name] != nil || !f.Mode().IsRegular() {
			return errors.New("unexpected or duplicate export entry")
		}
		entries[f.Name] = f
	}
	mf, df := entries["manifest.json"], entries["database.sqlite"]
	if mf == nil || df == nil || mf.UncompressedSize64 > uint64(maxExportManifestBytes) || df.UncompressedSize64 == 0 || df.UncompressedSize64 > uint64(maxExportDatabaseBytes) {
		return errors.New("invalid export entry size")
	}
	mr, err := mf.Open()
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(&recoveryContextReader{ctx: ctx, r: mr}, maxExportManifestBytes+1))
	err = errors.Join(err, mr.Close())
	if err != nil {
		return err
	}
	if int64(len(raw)) > maxExportManifestBytes {
		return errors.New("manifest exceeds size limit")
	}
	var m ExportManifest
	// Reject duplicate fields, including unknown fields, to avoid ambiguous manifests.
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return errors.New("invalid export manifest")
	}
	seen := map[string]bool{}
	for dec.More() {
		token, e := dec.Token()
		if e != nil {
			return e
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return errors.New("duplicate or invalid manifest field")
		}
		if key != "format" && key != "tenant_key" && key != "sha256" && key != "bytes" {
			return errors.New("unknown manifest field")
		}
		seen[key] = true
		var value json.RawMessage
		if e = dec.Decode(&value); e != nil {
			return e
		}
	}
	if _, err = dec.Token(); err != nil {
		return err
	}
	var extra any
	if err = dec.Decode(&extra); err != io.EOF {
		return errors.New("invalid manifest trailing content")
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		return err
	}
	digest, err := hex.DecodeString(m.SHA256)
	if m.Format != exportFormat || strings.TrimSpace(m.TenantKey) == "" || len(digest) != sha256.Size || err != nil || m.SHA256 != strings.ToLower(m.SHA256) || m.Bytes <= 0 || m.Bytes > maxExportDatabaseBytes || uint64(m.Bytes) != df.UncompressedSize64 {
		return errors.New("invalid export manifest")
	}
	dr, err := df.Open()
	if err != nil {
		return err
	}
	dbPath := filepath.Join(dir, "database.sqlite")
	dbout, err := os.OpenFile(dbPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		dr.Close()
		return err
	}
	hash := sha256.New()
	n, copyErr = io.Copy(io.MultiWriter(dbout, hash), io.LimitReader(&recoveryContextReader{ctx: ctx, r: dr}, maxExportDatabaseBytes+1))
	err = errors.Join(copyErr, dr.Close(), dbout.Close())
	if err != nil {
		return err
	}
	if n != m.Bytes || hex.EncodeToString(hash.Sum(nil)) != m.SHA256 {
		return errors.New("export database checksum or size mismatch")
	}
	if err = inspectExportDatabase(ctx, dbPath, m.TenantKey); err != nil {
		return fmt.Errorf("export database verification: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return fn(m, dbPath)
}

func inspectExportDatabase(ctx context.Context, path, id string) (err error) {
	d, err := openInspectionDB(path, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	checks, err := diagnosticStrings(ctx, d, "PRAGMA integrity_check")
	if err != nil {
		return err
	}
	if len(checks) != 1 || checks[0] != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	var count int
	if err = d.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE lower(name) = '_tenancy_identity'").Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return verifyIdentity(ctx, d, id)
	}
	return nil
}
