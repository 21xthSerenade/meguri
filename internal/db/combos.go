package db

import (
	"context"
	"fmt"
	"time"
)

// Combo is a Smart Combo (B11): a named chain of provider+model
// members, stored as one row in smart_combos plus ordered rows in
// combo_members. It is a usable virtual provider: the API's
// POST /api/v3/combos/{id}/use runs Engine.ChatCombo over it.
type Combo struct {
	ID        string
	Name      string
	Members   []ComboMember
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ComboMember is one (provider, model) step of a combo, in order.
type ComboMember struct {
	ProviderID string
	Model      string
}

// CreateCombo inserts a combo and its members.
func (d *DB) CreateCombo(ctx context.Context, c Combo) error {
	if c.ID == "" || c.Name == "" {
		return fmt.Errorf("db: combo id and name are required")
	}
	if len(c.Members) == 0 {
		return fmt.Errorf("db: combo %q needs at least one member", c.ID)
	}
	now := nowUTC()
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO smart_combos (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		c.ID, c.Name, now, now); err != nil {
		return fmt.Errorf("db: create combo %q: %w", c.ID, err)
	}
	for i, m := range c.Members {
		if _, err := d.sql.ExecContext(ctx,
			`INSERT INTO combo_members (combo_id, position, provider_id, model) VALUES (?, ?, ?, ?)`,
			c.ID, i, m.ProviderID, m.Model); err != nil {
			return fmt.Errorf("db: create combo member %d: %w", i, err)
		}
	}
	return nil
}

// ListCombos returns every combo with its members, in member order.
func (d *DB) ListCombos(ctx context.Context) ([]Combo, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, name, created_at, updated_at FROM smart_combos ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("db: list combos: %w", err)
	}
	defer rows.Close()
	out := []Combo{}
	for rows.Next() {
		var c Combo
		var created, updated string
		if err := rows.Scan(&c.ID, &c.Name, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan combo: %w", err)
		}
		c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		members, err := d.comboMembers(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Members = members
	}
	return out, nil
}

// GetCombo returns one combo by id.
func (d *DB) GetCombo(ctx context.Context, id string) (Combo, error) {
	var c Combo
	var created, updated string
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, name, created_at, updated_at FROM smart_combos WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &created, &updated)
	if err != nil {
		return Combo{}, fmt.Errorf("db: get combo %q: %w", id, err)
	}
	c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
	members, err := d.comboMembers(ctx, id)
	if err != nil {
		return Combo{}, err
	}
	c.Members = members
	return c, nil
}

func (d *DB) comboMembers(ctx context.Context, comboID string) ([]ComboMember, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT provider_id, model FROM combo_members WHERE combo_id = ? ORDER BY position`, comboID)
	if err != nil {
		return nil, fmt.Errorf("db: list combo members: %w", err)
	}
	defer rows.Close()
	out := []ComboMember{}
	for rows.Next() {
		var m ComboMember
		if err := rows.Scan(&m.ProviderID, &m.Model); err != nil {
			return nil, fmt.Errorf("db: scan combo member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteCombo removes a combo and its members.
func (d *DB) DeleteCombo(ctx context.Context, id string) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM combo_members WHERE combo_id = ?`, id); err != nil {
		return fmt.Errorf("db: delete combo members %q: %w", id, err)
	}
	res, err := d.sql.ExecContext(ctx, `DELETE FROM smart_combos WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete combo %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("db: combo %q not found", id)
	}
	return nil
}
