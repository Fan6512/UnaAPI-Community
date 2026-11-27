package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	_ "github.com/go-sql-driver/mysql"
)

// rootMarker 是仓库根目录的定位标记。公开候选不包含 docs/aegis 私有规划文件，
// 因此使用随仓库发布的根 LICENSE 作为标记，避免 CLI 在公开克隆中无法定位仓库根。
const rootMarker = "LICENSE"

const relativeChecklist = "docs/aegis/specs/2026-07-18-model-admission-checklist.yaml"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "模型目录操作失败：", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("需要子命令：validate、import-candidates 或 enable")
	}
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}
	switch args[0] {
	case "validate":
		fs := flag.NewFlagSet("validate", flag.ContinueOnError)
		file := fs.String("file", filepath.Join(repoRoot, filepath.FromSlash(relativeChecklist)), "准入 YAML 路径")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		document, err := billing.LoadAdmissionDocument(*file)
		if err != nil {
			return err
		}
		fmt.Printf("模型准入清单格式有效，共 %d 个候选条目。\n", len(document.Models))
		return nil
	case "import-candidates":
		fs := flag.NewFlagSet("import-candidates", flag.ContinueOnError)
		file := fs.String("file", filepath.Join(repoRoot, filepath.FromSlash(relativeChecklist)), "准入 YAML 路径")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		document, err := billing.LoadAdmissionDocument(*file)
		if err != nil {
			return err
		}
		return withService(repoRoot, func(ctx context.Context, service *billing.AdmissionService) error {
			if err := service.ImportCandidates(ctx, document); err != nil {
				return err
			}
			fmt.Printf("已导入 %d 个 candidate；未执行任何 enabled 提升。\n", len(document.Models))
			return nil
		})
	case "enable":
		return errors.New("enable CLI 已冻结；模型必须通过 Admin 四道发布闸门")
	default:
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

func withService(repoRoot string, action func(context.Context, *billing.AdmissionService) error) error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	if dsn == "" {
		return errors.New("MYSQL_DSN 未配置")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("初始化 MySQL: %w", err)
	}
	defer db.Close()
	repository := billingmysql.New(db)
	service, err := billing.NewAdmissionService(repository, repoRoot)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return action(ctx, service)
}

func findRepoRoot() (string, error) {
	current, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("读取当前目录: %w", err)
	}
	for {
		candidate := filepath.Join(current, rootMarker)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", errors.New("未找到 UnaAPI 仓库根目录；请在仓库内执行")
		}
		current = parent
	}
}
