package testgate

import (
	"strings"
	"testing"
)

func TestDesktopStructureAndArtifactValidation(t *testing.T) {
	validExe := append([]byte("MZ"), []byte("\x90\x00\x03\x00\x00\x00")...)

	t.Run("electron valid structure and artifact", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","main":"main.js","devDependencies":{"electron":"^30.0.0"}}`)
		writeTestFile(t, dir, "main.js", "const { app } = require('electron');\n")
		writeTestFile(t, dir, "dist/MyApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Framework != "Electron" || res.Check.Status != "passed" {
			t.Fatalf("expected electron pass, got %+v", res)
		}
		if len(res.Artifacts) != 1 || !res.Artifacts[0].Valid || res.Artifacts[0].SizeBytes != int64(len(validExe)) {
			t.Fatalf("unexpected artifacts: %+v", res.Artifacts)
		}
		if !strings.Contains(res.Check.Summary, "实际安装与启动需在目标桌面系统上验证") {
			t.Fatalf("summary must not overclaim installation verification: %q", res.Check.Summary)
		}
	})

	t.Run("electron missing main field", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","devDependencies":{"electron":"^30.0.0"}}`)
		writeTestFile(t, dir, "dist/MyApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "main") {
			t.Fatalf("missing electron main field must fail: %+v", res.Check)
		}
	})

	t.Run("electron main file missing", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","main":"missing.js","devDependencies":{"electron":"^30.0.0"}}`)
		writeTestFile(t, dir, "dist/MyApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "不存在") {
			t.Fatalf("missing electron main file must fail: %+v", res.Check)
		}
	})

	t.Run("electron main file empty", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","main":"main.js","devDependencies":{"electron":"^30.0.0"}}`)
		writeTestFile(t, dir, "main.js", "")
		writeTestFile(t, dir, "dist/MyApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "为空") {
			t.Fatalf("empty electron main file must fail: %+v", res.Check)
		}
	})

	t.Run("tauri missing config", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "src-tauri/target/release/MatrixApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Framework != "Tauri" || res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "tauri.conf.json") {
			t.Fatalf("tauri without config must fail: %+v", res)
		}
	})

	t.Run("tauri empty config", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "src-tauri/tauri.conf.json", "")
		writeTestFile(t, dir, "src-tauri/target/release/MatrixApp.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "为空") {
			t.Fatalf("empty tauri config must fail: %+v", res.Check)
		}
	})

	t.Run("empty executable artifact fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "src-tauri/tauri.conf.json", `{"productName":"Matrix"}`)
		writeTestFile(t, dir, "src-tauri/target/release/MatrixApp.exe", "")
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" {
			t.Fatalf("empty artifact must fail: %+v", res)
		}
		if len(res.Artifacts) != 1 || res.Artifacts[0].Valid || res.Artifacts[0].SizeBytes != 0 || !strings.Contains(res.Artifacts[0].Issue, "0") {
			t.Fatalf("empty artifact should be recorded as invalid size 0: %+v", res.Artifacts)
		}
	})

	t.Run("fake exe magic fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "src-tauri/tauri.conf.json", `{"productName":"Matrix"}`)
		writeTestFile(t, dir, "src-tauri/target/release/MatrixApp.exe", "not a real executable")
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "无效") {
			t.Fatalf("invalid PE header must fail: %+v", res.Check)
		}
		if len(res.Artifacts) != 1 || res.Artifacts[0].Valid || !strings.Contains(res.Artifacts[0].Issue, "MZ") {
			t.Fatalf("invalid exe issue should mention MZ header: %+v", res.Artifacts)
		}
	})

	t.Run("valid appimage and deb artifacts pass", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "src-tauri/tauri.conf.json", `{"productName":"Matrix"}`)
		writeTestFile(t, dir, "dist/Matrix.AppImage", "\x7fELF\x02\x01\x01\x00")
		writeTestFile(t, dir, "dist/matrix_1.0_amd64.deb", "!<arch>\ndebian-binary")
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "passed" || len(res.Artifacts) != 2 {
			t.Fatalf("valid appimage + deb should pass: %+v", res)
		}
	})

	t.Run("wails config validated", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "wails.json", `{"name":"MatrixWails"}`)
		writeTestFile(t, dir, "build/bin/MatrixWails.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Framework != "Wails" || res.Check.Status != "passed" {
			t.Fatalf("wails with config and artifact should pass: %+v", res)
		}

		emptyDir := t.TempDir()
		writeTestFile(t, emptyDir, "wails.json", "")
		writeTestFile(t, emptyDir, "build/bin/MatrixWails.exe", string(validExe))
		emptyRes := RunDesktopArtifactCheck(emptyDir)
		if emptyRes.Check.Status != "failed" || !strings.Contains(emptyRes.Check.Summary, "为空") {
			t.Fatalf("empty wails.json must fail: %+v", emptyRes.Check)
		}
	})

	t.Run("unknown framework requires usable entry structure", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "dist/App.exe", string(validExe))
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "入口结构") {
			t.Fatalf("unknown framework without entry structure must fail: %+v", res.Check)
		}

		withMain := t.TempDir()
		writeTestFile(t, withMain, "main.go", "package main\nfunc main() {}\n")
		writeTestFile(t, withMain, "dist/App.exe", string(validExe))
		okRes := RunDesktopArtifactCheck(withMain)
		if okRes.Check.Status != "passed" || !strings.Contains(okRes.Check.Summary, "通用桌面入口") {
			t.Fatalf("generic desktop entry should pass: %+v", okRes)
		}
	})

	t.Run("no artifact is skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","main":"main.js","devDependencies":{"electron":"^30"}}`)
		writeTestFile(t, dir, "main.js", "console.log('electron');\n")
		res := RunDesktopArtifactCheck(dir)
		if res.Check.Status != "skipped" || len(res.Artifacts) != 0 {
			t.Fatalf("missing artifacts should be skipped: %+v", res)
		}
	})
}

func TestGeneralDeliverableRules(t *testing.T) {
	longReadme := "# Demo 项目\n\n这是一个内容足够长的 README 说明文档，用于验证交付物完整性规则。\n"

	t.Run("valid readme with tests passes", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "README.md", longReadme)
		writeTestFile(t, dir, "core_test.go", "package core\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "passed" || !res.Summary.HasReadme || !res.Summary.ReadmeValid {
			t.Fatalf("expected general pass, got %+v", res)
		}
		if res.Summary.ReadmeChars <= 20 || res.Summary.TestFileCount != 1 || res.Summary.DocCount != 1 || res.Summary.OutputCount != 0 {
			t.Fatalf("unexpected summary counts: %+v", res.Summary)
		}
		if !strings.Contains(res.Check.Summary, "文档 1 个") || !strings.Contains(res.Check.Summary, "测试文件 1 个") {
			t.Fatalf("summary should include counts: %q", res.Check.Summary)
		}
	})

	t.Run("valid readme with build output passes", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "README.md", longReadme)
		writeTestFile(t, dir, "dist/app.js", "console.log('built');\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "passed" || res.Summary.OutputCount != 1 || res.Summary.TestFileCount != 0 {
			t.Fatalf("build output should satisfy deliverable completeness: %+v", res)
		}
	})

	t.Run("short readme fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "README.md", "# Demo")
		writeTestFile(t, dir, "core_test.go", "package core\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "failed" || res.Summary.ReadmeValid || !strings.Contains(res.Check.Summary, "过短") {
			t.Fatalf("short README must fail: %+v", res)
		}
	})

	t.Run("empty readme fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "README.md", "   \n\t\n")
		writeTestFile(t, dir, "core_test.go", "package core\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "failed" || res.Summary.ReadmeChars != 0 {
			t.Fatalf("empty README must fail: %+v", res)
		}
	})

	t.Run("missing readme with tests fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "core_test.go", "package core\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "缺少 README") {
			t.Fatalf("missing README with tests must fail: %+v", res)
		}
	})

	t.Run("readme only without tests or outputs fails", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "README.md", longReadme)
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "未检测到自动化测试文件或构建产物") {
			t.Fatalf("README without evidence must fail: %+v", res)
		}
	})

	t.Run("empty project is skipped", func(t *testing.T) {
		dir := t.TempDir()
		res := RunGeneralDeliverableCheck(dir)
		if res.Check.Status != "skipped" || res.Summary.HasReadme {
			t.Fatalf("empty dir should be skipped: %+v", res)
		}
	})

	t.Run("nested readme does not count as root readme", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "docs/README.md", longReadme)
		writeTestFile(t, dir, "core_test.go", "package core\n")
		res := RunGeneralDeliverableCheck(dir)
		if res.Summary.HasReadme || res.Check.Status != "failed" {
			t.Fatalf("nested README must not satisfy root README requirement: %+v", res)
		}
	})
}
