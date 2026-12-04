package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/grantstephens/parley/listcore"
)

const (
	// defaultSlug names the list a fresh installation starts with. It is short,
	// not tied to any group, and reads cleanly in the addresses it ends up in:
	// /lists/main/archive, /admin/main/members.
	defaultSlug = "main"
	// defaultListName is what the list is called until its owner renames it.
	defaultListName = "Main list"
)

// bootstrapList gives a new installation its first list, so a freshly started
// container works without running a setup command. It does nothing when the
// database already has a list, so restarts and existing installations are
// untouched. The owner comes from PARLEY_OWNER_EMAIL; without one the list is
// still created but nobody can sign in until an owner is added.
func bootstrapList(ctx context.Context, st adminStore, c config, log *slog.Logger) error {
	lists, err := st.Lists(ctx)
	if err != nil {
		return fmt.Errorf("checking for lists: %w", err)
	}
	if len(lists) > 0 {
		return nil
	}
	nl := listcore.NewList(defaultSlug, c.ListName, c.ListAddress)
	nl.SubjectTag = c.ListPrefix
	l, err := st.CreateList(ctx, nl)
	if err != nil {
		return fmt.Errorf("creating the first list: %w", err)
	}
	if c.OwnerEmail == "" {
		log.Warn("created the first list, but PARLEY_OWNER_EMAIL is not set so nobody can sign in yet",
			"slug", l.Slug, "address", l.Address,
			"fix", "set PARLEY_OWNER_EMAIL and restart, or run: parley member add "+l.Slug+" you@example.org --role owner")
		return nil
	}
	if _, err := st.AddMember(ctx, l.ID, listcore.Member{Email: c.OwnerEmail, DisplayName: c.OwnerName}, listcore.RoleOwner, l.DefaultMode); err != nil {
		return fmt.Errorf("adding the owner: %w", err)
	}
	log.Info("created the first list", "slug", l.Slug, "address", l.Address, "owner", c.OwnerEmail)
	return nil
}
