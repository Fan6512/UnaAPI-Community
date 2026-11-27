package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	adminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/mysqlrepo"
	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"golang.org/x/crypto/bcrypt"
)

const confirmationPrefix = "UNAAPI_ADMIN_OFFLINE_RECOVERY_V1="

type recoveryInput struct {
	email    string
	password []byte
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	input, err := readInput(
		strings.TrimSpace(os.Getenv("ADMIN_RECOVERY_EMAIL_FILE")),
		strings.TrimSpace(os.Getenv("ADMIN_RECOVERY_PASSWORD_FILE")),
		strings.TrimSpace(os.Getenv("ADMIN_RECOVERY_CONFIRMATION_FILE")),
		strings.TrimSpace(os.Getenv("ADMIN_RECOVERY_REASON_FILE")),
	)
	if err != nil {
		return err
	}
	defer clear(input.password)
	if dsn == "" {
		return errors.New("缺少 MYSQL_DSN")
	}

	hash, err := bcrypt.GenerateFromPassword(input.password, 12)
	clear(input.password)
	if err != nil {
		return errors.New("生成管理员密码哈希失败")
	}

	db, err := authmysql.OpenMigrations(dsn)
	if err != nil {
		return errors.New("连接管理员恢复存储失败")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := adminmysql.New(db).RecoverAdmin(ctx, adminauth.RecoverAdminCommand{
		Email:        input.email,
		PasswordHash: string(hash),
		At:           time.Now().UTC(),
	})
	if err != nil {
		return errors.New("离线管理员恢复失败")
	}
	log.Printf("UnaAPI 管理员离线恢复完成：id=%s；未输出密码、MFA 密钥或恢复码", result.AccountID)
	return nil
}

func readInput(emailFile, passwordFile, confirmationFile, reasonFile string) (recoveryInput, error) {
	if emailFile == "" || passwordFile == "" || confirmationFile == "" || reasonFile == "" {
		return recoveryInput{}, errors.New("缺少管理员恢复输入文件")
	}
	emailBytes, err := os.ReadFile(emailFile)
	if err != nil {
		return recoveryInput{}, errors.New("读取管理员恢复邮箱失败")
	}
	passwordBytes, err := os.ReadFile(passwordFile)
	if err != nil {
		return recoveryInput{}, errors.New("读取管理员恢复密码失败")
	}
	email := strings.ToLower(strings.TrimSpace(string(emailBytes)))
	password := append([]byte(nil), bytes.TrimSpace(passwordBytes)...)
	clear(passwordBytes)
	if !strings.Contains(email, "@") || len(password) < 16 {
		clear(password)
		return recoveryInput{}, errors.New("管理员恢复输入无效")
	}
	confirmation, err := os.ReadFile(confirmationFile)
	if err != nil {
		clear(password)
		return recoveryInput{}, errors.New("读取管理员恢复确认失败")
	}
	confirmed := string(bytes.TrimSpace(confirmation)) == confirmationPrefix+email
	clear(confirmation)
	if !confirmed {
		clear(password)
		return recoveryInput{}, errors.New("管理员恢复确认与目标不匹配")
	}
	reason, err := os.ReadFile(reasonFile)
	if err != nil {
		clear(password)
		return recoveryInput{}, errors.New("读取管理员恢复理由失败")
	}
	length := len([]rune(strings.TrimSpace(string(reason))))
	clear(reason)
	if length < 2 || length > 500 {
		clear(password)
		return recoveryInput{}, errors.New("管理员恢复理由无效")
	}
	return recoveryInput{email: email, password: password}, nil
}

func clear(value []byte) {
	for index := range value {
		value[index] = 0
	}
}
