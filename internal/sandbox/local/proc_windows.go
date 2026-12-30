//go:build windows

package local

import (
	"os/exec"
	"strconv"
)

// configureCmdProcessGroup 在 Windows 上保持默认进程配置，终止时通过 taskkill /T /F 清理整棵进程树。
func configureCmdProcessGroup(_ *exec.Cmd) {}

// killProcessTree 强制终止指定命令及其全部子进程，避免后台派生子进程持有标准输出句柄导致命令永久阻塞或遗留孤儿进程。
func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}
	// /T 递归终止所有子进程，/F 强制终止，避免 Start-Process/go run 等派生的后台进程残留。
	killCmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	if err := killCmd.Run(); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}
