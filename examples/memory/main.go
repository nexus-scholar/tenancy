// Command memory demonstrates isolated Laravel AI conversation storage without a model provider.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/ai"
	"go.laravel.com/db"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) (err error) {
	dir, err := os.MkdirTemp("", "tenant-memory-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	m, err := tenancy.New(tenancy.Config{
		Directory:  dir,
		Registry:   tenancy.RegistryFunc(func(_ context.Context, id string) (bool, error) { return id == "alpha" || id == "beta", nil }),
		Migrations: []db.Migration{{Name: "create_ai_tables", Run: ai.CreateTables}},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.Close(context.Background())) }()
	owner := ai.OwnerFor("same-user")
	for _, tenant := range []string{"alpha", "beta"} {
		if err = m.Provision(ctx, tenant); err != nil {
			return err
		}
		if _, err = m.Migrate(ctx, tenant); err != nil {
			return err
		}
		id := string(ai.NewConversationID())
		if err = m.Write(ctx, tenant, func(c context.Context) error {
			_, e := db.Exec(c, "INSERT INTO agent_conversations (id, user_id, agent, title, created_at, updated_at) VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)", id, owner.UserID, "example", tenant+" conversation")
			return e
		}); err != nil {
			return err
		}
	}
	for _, tenant := range []string{"alpha", "beta"} {
		if err = m.Read(ctx, tenant, func(c context.Context) error {
			conversations, e := ai.Conversations().ListFor(c, owner, 10)
			if e != nil {
				return e
			}
			if len(conversations) != 1 || conversations[0].Title != tenant+" conversation" {
				return fmt.Errorf("tenant %s: unexpected conversations: %+v", tenant, conversations)
			}
			fmt.Printf("%s: %s\n", tenant, conversations[0].Title)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
