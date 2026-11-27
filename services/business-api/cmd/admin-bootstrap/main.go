package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	adminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/mysqlrepo"
	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	emailFile := strings.TrimSpace(os.Getenv("ADMIN_BOOTSTRAP_EMAIL_FILE"))
	passwordFile := strings.TrimSpace(os.Getenv("ADMIN_BOOTSTRAP_PASSWORD_FILE"))
	adoptExisting := strings.EqualFold(strings.TrimSpace(os.Getenv("ADMIN_BOOTSTRAP_ADOPT_EXISTING")), "true")
	if dsn == "" || emailFile == "" || passwordFile == "" {
		return errors.New("MYSQL_DSN, ADMIN_BOOTSTRAP_EMAIL_FILE and ADMIN_BOOTSTRAP_PASSWORD_FILE are required")
	}
	emailBytes, err := os.ReadFile(emailFile)
	if err != nil {
		return errors.New("read admin bootstrap email")
	}
	passwordBytes, err := os.ReadFile(passwordFile)
	if err != nil {
		return errors.New("read admin bootstrap password")
	}
	email := strings.ToLower(strings.TrimSpace(string(emailBytes)))
	password := bytes.TrimSpace(passwordBytes)
	if !strings.Contains(email, "@") || len(password) < 16 {
		clear(passwordBytes)
		return errors.New("invalid bootstrap input")
	}
	hash, err := bcrypt.GenerateFromPassword(password, 12)
	clear(passwordBytes)
	if err != nil {
		return err
	}
	db, err := authmysql.OpenMigrations(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	idBytes := make([]byte, 16)
	if _, err = rand.Read(idBytes); err != nil {
		return err
	}
	id := hex.EncodeToString(idBytes)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	outcome, err := adminmysql.New(db).BootstrapAdmin(ctx, id, email, string(hash), adoptExisting, time.Now().UTC())
	if err != nil {
		return err
	}
	switch outcome {
	case adminmysql.BootstrapCreated:
		log.Printf("UnaAPI administrator bootstrap complete: id=%s; initial password was not printed", id)
	case adminmysql.BootstrapAdopted:
		log.Print("UnaAPI legacy administrator adoption complete; initial password was not printed")
	default:
		log.Print("UnaAPI administrator bootstrap already complete; no account or password was changed")
	}
	return nil
}
