//go:build integration

package tasks_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/teo-garcia/gin-template-monolith/internal/config"
	"github.com/teo-garcia/gin-template-monolith/internal/modules/tasks"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/database"
)

func TestGORMRepositoryLifecycle(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("TEST_DATABASE_URL is required for integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	cfg := config.Config{Database: config.Database{
		URL:         databaseURL,
		PoolMax:     5,
		PoolMin:     1,
		MaxLifetime: time.Hour,
		ConnTimeout: 5 * time.Second,
	}}
	db, err := database.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close(db) })

	// Check the actual connection, including any URL query overrides.
	tx := db.WithContext(ctx).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() {
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("roll back integration test: %v", err)
		}
	})

	var name string
	if err := tx.Raw("SELECT current_database()").Scan(&name).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, "_test") {
		t.Fatal("integration tests require a database name ending in _test")
	}

	// Keep every query on one connection. The temporary table starts empty,
	// uses the migrated columns and indexes, and cannot outlive this test.
	if err := tx.Exec("CREATE TEMP TABLE tasks (LIKE public.tasks INCLUDING ALL) ON COMMIT DROP").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path = pg_temp").Error; err != nil {
		t.Fatal(err)
	}

	repository := tasks.NewGORMRepository(tx)
	description := "stored by GORM"

	low, err := repository.Create(ctx, tasks.Task{
		ID:       "integration-low",
		Title:    "Low priority",
		Status:   tasks.StatusPending,
		Priority: 2,
	})
	if err != nil {
		t.Fatalf("create low-priority task: %v", err)
	}
	high, err := repository.Create(ctx, tasks.Task{
		ID:          "integration-high",
		Title:       "High priority",
		Description: &description,
		Status:      tasks.StatusInProgress,
		Priority:    8,
	})
	if err != nil {
		t.Fatalf("create high-priority task: %v", err)
	}
	if low.CreatedAt.IsZero() || high.UpdatedAt.IsZero() {
		t.Fatal("database timestamps were not populated")
	}

	minimumPriority := 5
	status := tasks.StatusInProgress
	items, total, err := repository.List(ctx, tasks.ListFilter{
		Status:   &status,
		Priority: &minimumPriority,
		Page:     1,
		PageSize: 10,
	})
	if err != nil {
		t.Fatalf("list filtered tasks: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != high.ID {
		t.Fatalf("filtered list = (%v, %d), want only %s", items, total, high.ID)
	}

	title := "Updated without replacing omitted fields"
	completed := tasks.StatusCompleted
	updated, err := repository.Update(ctx, high.ID, tasks.UpdateInput{
		Title:  &title,
		Status: &completed,
	})
	if err != nil {
		t.Fatalf("update task: %v", err)
	}
	if updated.Title != title || updated.Status != completed || updated.Priority != high.Priority {
		t.Fatalf("partial update replaced persisted fields: %+v", updated)
	}
	if updated.Description == nil || *updated.Description != description {
		t.Fatalf("partial update lost description: %+v", updated.Description)
	}

	cleared, err := repository.Update(ctx, high.ID, tasks.UpdateInput{
		Description: tasks.OptionalString{Set: true},
	})
	if err != nil {
		t.Fatalf("clear description: %v", err)
	}
	if cleared.Description != nil || cleared.CreatedAt.Location() != time.UTC {
		t.Fatalf("description null must clear the column and times must be UTC: %+v", cleared)
	}

	if err := repository.SoftDelete(ctx, high.ID); err != nil {
		t.Fatalf("soft delete task: %v", err)
	}
	if _, err := repository.GetByID(ctx, high.ID); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("get soft-deleted task error = %v, want ErrNotFound", err)
	}
	if err := repository.SoftDelete(ctx, high.ID); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("repeat soft delete error = %v, want ErrNotFound", err)
	}

	items, total, err = repository.List(ctx, tasks.ListFilter{Page: 2, PageSize: 10})
	if err != nil {
		t.Fatalf("list empty page: %v", err)
	}
	if len(items) != 0 || total != 1 {
		t.Fatalf("empty page = (%v, %d), want no rows and total 1", items, total)
	}
}
