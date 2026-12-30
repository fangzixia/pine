//go:build !windows

package local

import (
	"os/exec"
	"syscall"
)

// configureCmdProcessGroup 在类 Unix 平台上为子命令分配独立进程组，便于取消或超时时一次性回收整棵进程树。
func configureCmdProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessTree 向独立进程组发送 SIGKILL，确保由 Shell 派生的所有子进程随主命令一同退出。
func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}
