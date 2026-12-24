package auth

import (
	"path/filepath"
	"testing"

	"airtak/services/api/internal/config"
	"airtak/services/api/internal/database"
	"airtak/services/api/internal/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestAnonymousUsernameCollisionRetriesInsideTransaction(t *testing.T) {
	previous := database.DB
	db, err := database.InitDB(&config.Config{DatabaseURL: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection, _ := db.DB(); connection.Close(); database.DB = previous })
	existing := models.User{ID: uuid.New(), Username: "TakenName"}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	user := models.User{ID: uuid.New(), IsAnonymous: true}
	attempts := 0
	if err := db.Transaction(func(tx *gorm.DB) error {
		return insertAnonymousUser(tx, &user, func() string {
			attempts++
			if attempts == 1 {
				return existing.Username
			}
			return "AvailableName"
		})
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || user.Username != "AvailableName" {
		t.Fatalf("username = %q after %d attempts", user.Username, attempts)
	}
}
