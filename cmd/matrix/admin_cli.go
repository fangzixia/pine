package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"matrix/internal/store"
)

// runAdminCommand 提供运维持久化操作：查看/授予/回收系统管理员，复用与 HTTP 服务相同的最后管理员保护逻辑。
func runAdminCommand(ctx context.Context, repo *store.PGStore, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: matrix admin list | grant --email <email> | revoke --email <email>")
	}
	switch args[0] {
	case "list":
		users, err := repo.ListAdminUsers(ctx, "", 200)
		if err != nil {
			return err
		}
		for _, u := range users {
			fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", u.Email, u.PlatformRole, u.ID)
		}
		return nil
	case "grant", "revoke":
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		email := fs.String("email", "", "用户邮箱")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		addr := strings.ToLower(strings.TrimSpace(*email))
		if addr == "" {
			return fmt.Errorf("必须提供 --email")
		}
		userID, _, _, err := repo.FindUserByEmail(ctx, addr)
		if err != nil {
			return err
		}
		role := ""
		if args[0] == "grant" {
			role = "system_admin"
		}
		updated, err := repo.SetUserPlatformRole(ctx, userID, role)
		if err != nil {
			return err
		}
		if role == "" {
			fmt.Fprintf(os.Stdout, "已回收 %s 的系统管理员权限\n", updated.Email)
		} else {
			fmt.Fprintf(os.Stdout, "已授予 %s 系统管理员权限\n", updated.Email)
		}
		return nil
	default:
		return fmt.Errorf("未知子命令: %s（可用：list | grant | revoke）", args[0])
	}
}
