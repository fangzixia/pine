package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"

	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/store"
)

var bootstrapOrgSlugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}[A-Za-z0-9]$`)

// runAdminCommand 提供运维持久化操作：首次引导开户与查看/授予/回收系统管理员，复用与 HTTP 服务相同的保护逻辑。
func runAdminCommand(ctx context.Context, repo *store.PGStore, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: pine admin bootstrap --email <email> --password <password> [--org <name>] [--slug <slug>] | list | grant --email <email> | revoke --email <email>")
	}
	switch args[0] {
	case "bootstrap":
		fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
		email := fs.String("email", "", "初始系统管理员邮箱（必填）")
		password := fs.String("password", "", "初始登录密码（至少 8 位，必填）")
		displayName := fs.String("name", "", "显示名（默认取邮箱前缀）")
		orgName := fs.String("org", "默认组织", "初始团队组织名称")
		orgSlug := fs.String("slug", "default-org", "初始团队组织标识（2-40 位字母数字或连字符，首尾必须为字母或数字）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		addr := strings.ToLower(strings.TrimSpace(*email))
		if addr == "" || !strings.Contains(addr, "@") {
			return fmt.Errorf("必须提供有效的 --email")
		}
		if len(*password) < 8 || len(*password) > 128 {
			return fmt.Errorf("密码长度必须为 8-128 位")
		}
		slug := strings.TrimSpace(*orgSlug)
		if !bootstrapOrgSlugRe.MatchString(slug) {
			return fmt.Errorf("组织标识 --slug 仅支持 2-40 位字母、数字与连字符，且首尾必须为字母或数字")
		}
		name := strings.TrimSpace(*displayName)
		if name == "" {
			name, _, _ = strings.Cut(addr, "@")
		}
		orgTitle := strings.TrimSpace(*orgName)
		if orgTitle == "" {
			orgTitle = "默认组织"
		}
		hash, err := auth.HashPassword(*password)
		if err != nil {
			return fmt.Errorf("生成密码哈希失败: %w", err)
		}
		user, org, err := repo.BootstrapSystemAdmin(ctx, domain.BootstrapAdminInput{
			Email:        addr,
			DisplayName:  name,
			PasswordHash: hash,
			OrgName:      orgTitle,
			OrgSlug:      slug,
		})
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(os.Stdout, "已初始化系统管理员 %s（ID: %s）与初始组织 %s（slug: %s）\n", user.Email, user.ID, org.Name, org.Slug)
		return err
	case "list":
		users, err := repo.ListConsoleUsers(ctx, "", 200)
		if err != nil {
			return err
		}
		for _, u := range users {
			if _, err := fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", u.Email, u.PlatformRole, u.ID); err != nil {
				return err
			}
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
			_, err = fmt.Fprintf(os.Stdout, "已回收 %s 的系统管理员权限\n", updated.Email)
		} else {
			_, err = fmt.Fprintf(os.Stdout, "已授予 %s 系统管理员权限\n", updated.Email)
		}
		return err
	default:
		return fmt.Errorf("未知子命令: %s（可用：bootstrap | list | grant | revoke）", args[0])
	}
}
