// Command workspace demonstrates registration, a tenant migration and a scoped transaction.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) (err error) {
	dir, err := os.MkdirTemp("", "workspace-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	const id = "team-42"
	m, err := tenancy.New(tenancy.Config{
		Directory: dir,
		Registry: tenancy.RegistryFunc(func(_ context.Context, key string) (bool, error) {
			return key == id, nil
		}),
		Migrations: []db.Migration{{Name: "001_projects", Run: func(c context.Context) error {
			_, err := db.Exec(c, "CREATE TABLE projects (id INTEGER PRIMARY KEY, title TEXT NOT NULL)")
			return err
		}}},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.Close(context.Background())) }()
	if err = m.Provision(ctx, id); err != nil {
		return err
	}
	if _, err = m.Migrate(ctx, id); err != nil {
		return err
	}
	if err = m.Transaction(ctx, id, func(tx context.Context) error {
		_, err := db.Exec(tx, "INSERT INTO projects (title) VALUES (?)", "Field notes")
		return err
	}); err != nil {
		return err
	}
	return m.Read(ctx, id, func(c context.Context) error {
		titles, err := db.Select[string](c, "SELECT title FROM projects ORDER BY id")
		if err != nil {
			return err
		}
		fmt.Println(titles)
		return nil
	})
}
