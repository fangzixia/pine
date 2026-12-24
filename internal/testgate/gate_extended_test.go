package testgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"matrix/internal/domain"
	"matrix/internal/sandbox"
)

func findCheck(t *testing.T, checks []GateCheck, id string) GateCheck {
	t.Helper()
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", id, checks)
	return GateCheck{}
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGateInstallStepBlocksOnFailure(t *testing.T) {
	sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm ci":      {ExitCode: 1, Stderr: "npm ERR! lockfile mismatch"},
		"npm install": {ExitCode: 1, Stderr: "npm ERR! network unreachable"},
	}}
	report, err := NewGate().Run(context.Background(), sbx, GateSpec{
		SandboxID:  "sbx-1",
		InstallCmd: "npm ci",
		BuildCmd:   "npm run build",
		TestCmd:    "npm test",
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if report.Passed || report.Verified || report.BuildOK || report.TestOK {
		t.Fatalf("install failure must block build/test: %+v", report)
	}
	if len(sbx.ran) != 2 || sbx.ran[0] != "npm ci" || sbx.ran[1] != "npm install" {
		t.Fatalf("expected npm ci then npm install fallback only, got %v", sbx.ran)
	}
	installCheck := findCheck(t, report.Checks, "install")
	if installCheck.Status != "failed" || installCheck.Command != "npm ci" || !strings.Contains(installCheck.Output, "lockfile mismatch") {
		t.Fatalf("unexpected install check: %+v", installCheck)
	}
	if report.FailedCount != 1 || report.PassedCount != 1 || report.TotalCount != 2 {
		t.Fatalf("unexpected counts: passed=%d failed=%d total=%d", report.PassedCount, report.FailedCount, report.TotalCount)
	}
	details, ok := report.Details["install"].(map[string]any)
	if !ok {
		t.Fatalf("missing install details: %+v", report.Details)
	}
	if details["exit_code"] != 1 || details["fallback_command"] != "npm install" {
		t.Fatalf("unexpected install details: %+v", details)
	}
	if _, ok := details["duration_ms"]; !ok {
		t.Fatalf("install details should record duration_ms: %+v", details)
	}
}

func TestGateNpmCiFallsBackToNpmInstall(t *testing.T) {
	sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm ci":        {ExitCode: 1, Stderr: "npm ERR! package-lock out of sync"},
		"npm install":   {ExitCode: 0, Stdout: "added 32 packages"},
		"npm run build": {ExitCode: 0, Stdout: "built"},
		"npm test":      {ExitCode: 0, Stdout: "5 passed"},
	}}
	report, err := NewGate().Run(context.Background(), sbx, GateSpec{
		SandboxID:  "sbx-1",
		InstallCmd: "npm ci",
		BuildCmd:   "npm run build",
		TestCmd:    "npm test",
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.Passed || !report.Verified || !report.FullyVerified() {
		t.Fatalf("expected fully verified pass after fallback install, got %+v", report)
	}
	want := []string{"npm ci", "npm install", "npm run build", "npm test"}
	if strings.Join(sbx.ran, "|") != strings.Join(want, "|") {
		t.Fatalf("unexpected command order: %v", sbx.ran)
	}
	installCheck := findCheck(t, report.Checks, "install")
	if installCheck.Status != "passed" || !strings.Contains(installCheck.Command, "npm install") {
		t.Fatalf("unexpected install check: %+v", installCheck)
	}
	details := report.Details["install"].(map[string]any)
	if details["fallback_exit_code"] != 0 {
		t.Fatalf("expected fallback exit code 0, got %+v", details)
	}
}

func TestGateAutoDetectsLockfileInstall(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "package.json", `{"name":"demo","scripts":{"build":"vite build","test":"vitest run"}}`)
	writeTestFile(t, dir, "package-lock.json", `{"lockfileVersion":3}`)
	sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm ci":        {ExitCode: 0, Stdout: "added 12 packages"},
		"npm run build": {ExitCode: 0, Stdout: "built"},
		"npm test":      {ExitCode: 0, Stdout: "4 passed"},
	}}
	report, err := NewGate().Run(context.Background(), sbx, GateSpec{SandboxID: "sbx-1", WorkDir: dir}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.Passed || !report.Verified || !report.AutoDetected {
		t.Fatalf("expected auto-detected pass with install, got %+v", report)
	}
	if report.TotalCount != 4 || report.FailedCount != 0 {
		t.Fatalf("expected baseline+install+build+test checks, got %d checks (failed=%d): %+v", report.TotalCount, report.FailedCount, report.Checks)
	}
	if sbx.ran[0] != "npm ci" {
		t.Fatalf("install must run before build, got commands %v", sbx.ran)
	}

	// 仅有 package.json 而无锁文件时不得触发联网安装。
	noLockDir := t.TempDir()
	writeTestFile(t, noLockDir, "package.json", `{"name":"demo","scripts":{"build":"vite build"}}`)
	if detected := detectWorkspaceCommands(noLockDir); detected.installCmd != "" {
		t.Fatalf("package.json without lockfile must not generate install command, got %q", detected.installCmd)
	}
}

func TestDetectWorkspaceCommandsMonorepo(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "package.json", `{"private":true,"workspaces":["apps/*","packages/*"]}`)
	writeTestFile(t, dir, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeTestFile(t, dir, "apps/api/package.json", `{"name":"api","scripts":{"build":"tsc -p ."}}`)
	writeTestFile(t, dir, "apps/web/package.json", `{"name":"web","packageManager":"pnpm@9.0.0","scripts":{"build":"vite build","test":"vitest run"}}`)
	writeTestFile(t, dir, "packages/a/package.json", `{"name":"a","scripts":{"test":"vitest run"}}`)
	writeTestFile(t, dir, "packages/b/package.json", `{"name":"b","scripts":{"test":"jest"}}`)
	writeTestFile(t, dir, "packages/c/package.json", `{"name":"c","scripts":{"test":"vitest run"}}`)
	// 依赖目录与产物目录必须被跳过。
	writeTestFile(t, dir, "apps/web/node_modules/foo/package.json", `{"name":"foo","scripts":{"test":"vitest run"}}`)
	writeTestFile(t, dir, "apps/web/dist/package.json", `{"name":"dist-pkg","scripts":{"test":"jest"}}`)

	detected := detectWorkspaceCommands(dir)
	if detected.installCmd != "pnpm install" {
		t.Fatalf("expected root workspace pnpm install, got %q", detected.installCmd)
	}
	if !strings.Contains(detected.buildCmd, "cd apps/api && npm run build") ||
		!strings.Contains(detected.buildCmd, "cd apps/web && pnpm run build") {
		t.Fatalf("expected combined subproject build commands, got %q", detected.buildCmd)
	}
	if !strings.Contains(detected.testCmd, "cd apps/web && pnpm test") ||
		!strings.Contains(detected.testCmd, "cd packages/a && npm test") {
		t.Fatalf("expected combined subproject test commands, got %q", detected.testCmd)
	}
	if strings.Contains(detected.testCmd, "packages/c") || strings.Contains(detected.testCmd, "node_modules") || strings.Contains(detected.testCmd, "dist") {
		t.Fatalf("expected subproject cap of 4 and skipped dirs, got %q", detected.testCmd)
	}
	if !strings.Contains(detected.stackHint, "Node.js / Web") {
		t.Fatalf("unexpected stack hint: %q", detected.stackHint)
	}
}

func TestDetectWorkspaceCommandsWorkspaceRootScripts(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "package.json", `{"private":true,"workspaces":["apps/*"],"scripts":{"build":"turbo build"},"packageManager":"pnpm@9.0.0"}`)
	writeTestFile(t, dir, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeTestFile(t, dir, "apps/web/package.json", `{"name":"web","scripts":{"build":"vite build","test":"vitest run"}}`)
	detected := detectWorkspaceCommands(dir)
	if detected.buildCmd != "pnpm run build" {
		t.Fatalf("workspace root build script should win, got %q", detected.buildCmd)
	}
	if detected.testCmd != "cd apps/web && npm test" {
		t.Fatalf("missing root test script should fall back to subproject tests, got %q", detected.testCmd)
	}
	if detected.installCmd != "pnpm install" {
		t.Fatalf("expected pnpm install, got %q", detected.installCmd)
	}
}

func TestDetectNodePlaceholderAndFallbacks(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		wantTest  string
		wantBuild string
		wantInst  string
	}{
		{
			name:      "echo placeholder without deps",
			files:     map[string]string{"package.json": `{"scripts":{"build":"vite build","test":"echo \"Error: no test specified\" && exit 1"}}`},
			wantBuild: "npm run build",
		},
		{
			name:  "exit 1 placeholder",
			files: map[string]string{"package.json": `{"scripts":{"test":"exit 1"}}`},
		},
		{
			name:     "vitest dependency fallback",
			files:    map[string]string{"package.json": `{"scripts":{"test":"echo \"no tests yet\" && exit 1"},"devDependencies":{"vitest":"^2.0.0"}}`},
			wantTest: "npx vitest run",
		},
		{
			name:      "jest config fallback",
			files:     map[string]string{"package.json": `{"scripts":{"build":"tsc"}}`, "jest.config.js": "module.exports = {};"},
			wantTest:  "npx jest",
			wantBuild: "npm run build",
		},
		{
			name:      "vite config alone must not fake tests",
			files:     map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^5.0.0"}}`, "vite.config.ts": "export default {};"},
			wantBuild: "npm run build",
		},
		{
			name:      "pnpm lockfile",
			files:     map[string]string{"package.json": `{"scripts":{"build":"vite build","test":"vitest run"}}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			wantInst:  "pnpm install",
			wantBuild: "pnpm run build",
			wantTest:  "pnpm test",
		},
		{
			name:      "yarn lockfile",
			files:     map[string]string{"package.json": `{"scripts":{"build":"vite build","test":"vitest run"}}`, "yarn.lock": "# yarn lockfile\n"},
			wantInst:  "yarn install",
			wantBuild: "yarn build",
			wantTest:  "yarn test",
		},
		{
			name:      "bun lockfile",
			files:     map[string]string{"package.json": `{"scripts":{"build":"vite build","test":"vitest run"}}`, "bun.lockb": "binary"},
			wantInst:  "bun install",
			wantBuild: "bun run build",
			wantTest:  "bun run test",
		},
		{
			name:      "package manager field without lockfile",
			files:     map[string]string{"package.json": `{"packageManager":"pnpm@9.1.0","scripts":{"build":"vite build"}}`},
			wantBuild: "pnpm run build",
		},
		{
			name: "node_modules present skips install",
			files: map[string]string{
				"package.json":       `{"scripts":{"test":"vitest run"}}`,
				"package-lock.json":  `{"lockfileVersion":3}`,
				"node_modules/.keep": "",
			},
			wantTest: "npm test",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				writeTestFile(t, dir, rel, content)
			}
			detected := detectWorkspaceCommands(dir)
			if detected.testCmd != tc.wantTest {
				t.Errorf("testCmd = %q, want %q", detected.testCmd, tc.wantTest)
			}
			if detected.buildCmd != tc.wantBuild {
				t.Errorf("buildCmd = %q, want %q", detected.buildCmd, tc.wantBuild)
			}
			if detected.installCmd != tc.wantInst {
				t.Errorf("installCmd = %q, want %q", detected.installCmd, tc.wantInst)
			}
		})
	}
}

func TestDetectPythonStacks(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		wantTest string
		wantInst string
	}{
		{
			name: "uv project with pytest",
			files: map[string]string{
				"pyproject.toml":    "[project]\nname = \"demo\"\n[tool.pytest.ini_options]\n",
				"uv.lock":           "version = 1\n",
				"tests/test_app.py": "def test_ok():\n    assert True\n",
			},
			wantTest: "python -m pytest",
			wantInst: "uv sync",
		},
		{
			name: "requirements with pytest",
			files: map[string]string{
				"requirements.txt":   "pytest==8.0.0\n",
				"tests/test_calc.py": "def test_add():\n    assert 1 + 1 == 2\n",
			},
			wantTest: "python -m pytest",
			wantInst: "pip install -r requirements.txt",
		},
		{
			name: "poetry project",
			files: map[string]string{
				"pyproject.toml":       "[tool.poetry]\nname = \"demo\"\n[tool.pytest.ini_options]\n",
				"poetry.lock":          "[[package]]\nname = \"pytest\"\n",
				"tests/test_poetry.py": "def test_ok():\n    assert True\n",
			},
			wantTest: "python -m pytest",
			wantInst: "poetry install",
		},
		{
			name: "unittest project without pytest evidence",
			files: map[string]string{
				"setup.py":           "from setuptools import setup\n",
				"tests/test_unit.py": "import unittest\n",
			},
			wantTest: "python -m unittest discover -s tests",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				writeTestFile(t, dir, rel, content)
			}
			detected := detectWorkspaceCommands(dir)
			if detected.testCmd != tc.wantTest || detected.installCmd != tc.wantInst {
				t.Fatalf("detected test=%q install=%q, want test=%q install=%q", detected.testCmd, detected.installCmd, tc.wantTest, tc.wantInst)
			}
		})
	}

	// Python 项目没有任何测试文件时不应硬造测试命令。
	emptyDir := t.TempDir()
	writeTestFile(t, emptyDir, "pyproject.toml", "[project]\nname = \"demo\"\n")
	writeTestFile(t, emptyDir, "requirements.txt", "requests==2.0.0\n")
	if detected := detectWorkspaceCommands(emptyDir); detected.testCmd != "" || detected.buildCmd != "" || detected.installCmd != "" {
		t.Fatalf("python project without tests must not fabricate commands: %+v", detected)
	}
}

func TestDetectOtherStacks(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		wantBuild string
		wantTest  string
		wantInst  string
	}{
		{
			name:      "makefile build and test",
			files:     map[string]string{"Makefile": "build:\n\tgo build ./...\n\ntest:\n\tgo test ./...\n"},
			wantBuild: "make build",
			wantTest:  "make test",
		},
		{
			name:     "makefile test only",
			files:    map[string]string{"Makefile": "test:\n\tpytest\n"},
			wantTest: "make test",
		},
		{
			name:  "makefile variable assignment is not a target",
			files: map[string]string{"Makefile": "build := something\nrun:\n\techo hi\n"},
		},
		{
			name:      "maven project",
			files:     map[string]string{"pom.xml": "<project></project>"},
			wantBuild: "mvn -q -DskipTests package",
			wantTest:  "mvn test",
		},
		{
			name:      "gradle wrapper",
			files:     map[string]string{"build.gradle": "plugins {}", "gradlew": "#!/bin/sh\n"},
			wantBuild: "./gradlew build",
			wantTest:  "./gradlew test",
		},
		{
			name:      "gradle without wrapper",
			files:     map[string]string{"build.gradle.kts": "plugins {}"},
			wantBuild: "gradle build",
			wantTest:  "gradle test",
		},
		{
			name:      "dotnet csproj",
			files:     map[string]string{"App.csproj": "<Project></Project>"},
			wantBuild: "dotnet build",
			wantTest:  "dotnet test",
		},
		{
			name:     "php composer test script",
			files:    map[string]string{"composer.json": `{"scripts":{"test":"phpunit"}}`},
			wantTest: "composer test",
			wantInst: "composer install",
		},
		{
			name:     "php phpunit dependency",
			files:    map[string]string{"composer.json": `{"require-dev":{"phpunit/phpunit":"^11.0"}}`},
			wantTest: "vendor/bin/phpunit",
			wantInst: "composer install",
		},
		{
			name:     "ruby rspec",
			files:    map[string]string{"Gemfile": "gem 'rspec'\n", "spec/spec_helper.rb": ""},
			wantTest: "bundle exec rspec",
			wantInst: "bundle install",
		},
		{
			name:      "rust cargo",
			files:     map[string]string{"Cargo.toml": "[package]\nname = \"demo\"\n"},
			wantBuild: "cargo build",
			wantTest:  "cargo test",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				writeTestFile(t, dir, rel, content)
			}
			detected := detectWorkspaceCommands(dir)
			if detected.buildCmd != tc.wantBuild || detected.testCmd != tc.wantTest || detected.installCmd != tc.wantInst {
				t.Fatalf("detected build=%q test=%q install=%q, want build=%q test=%q install=%q",
					detected.buildCmd, detected.testCmd, detected.installCmd, tc.wantBuild, tc.wantTest, tc.wantInst)
			}
		})
	}
}

func TestGateBaselinePathVariants(t *testing.T) {
	cases := []struct {
		path string
		hit  bool
	}{
		{"./tests/baseline/flow_test.go", true},
		{`Tests\Baseline\login.cs`, true},
		{"repo/sub/tests/baseline/deep/a_test.go", true},
		{"tests/baseline/old.go -> tests/baseline/new.go", true},
		{"src/old.go -> tests/baseline/moved_test.go", true},
		{"tests/baseline/old.go -> src/new.go", true},
		{"tests/baseline2/x.go", false},
		{"mytests/baseline/x.go", false},
		{"src/tests/baseline_test.go", false},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			report, err := NewGate().Run(context.Background(), nil, GateSpec{
				Changed: []domain.FileChange{{Path: tc.path, ChangeType: "modified"}},
			}, nil)
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if tc.hit {
				if report.BaselineOK || report.Passed || report.FailedCount != 1 {
					t.Fatalf("expected baseline violation for %q, got %+v", tc.path, report)
				}
				check := findCheck(t, report.Checks, "baseline")
				if check.Status != "failed" || !strings.Contains(check.Output, "命中基线保护规则") || !strings.Contains(check.Output, tc.path) {
					t.Fatalf("unexpected baseline check: %+v", check)
				}
			} else {
				if !report.BaselineOK {
					t.Fatalf("path %q must not trigger baseline protection", tc.path)
				}
				if report.Unverified != true {
					t.Fatalf("expected unverified gate without commands, got %+v", report)
				}
			}
		})
	}
}

func TestGateBaselineHashVerification(t *testing.T) {
	dir := t.TempDir()
	content := "package baseline\n\nfunc TestGolden(t *testing.T) {}\n"
	writeTestFile(t, dir, "tests/baseline/golden_test.go", content)
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	hashes := map[string]string{"./tests/baseline/golden_test.go": strings.ToUpper(hash)}

	report, err := NewGate().Run(context.Background(), nil, GateSpec{WorkDir: dir, BaselineHashes: hashes}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.BaselineOK {
		t.Fatalf("matching baseline hash should pass, got %+v", report)
	}
	details := report.Details["baseline"].(map[string]any)
	if details["hash_checked"] != 1 {
		t.Fatalf("expected hash_checked=1, got %+v", details)
	}
	check := findCheck(t, report.Checks, "baseline")
	if check.Status != "passed" || !strings.Contains(check.Summary, "SHA-256") {
		t.Fatalf("unexpected baseline pass check: %+v", check)
	}

	// 篡改内容但保持路径不变，应被哈希校验拦截。
	writeTestFile(t, dir, "tests/baseline/golden_test.go", content+"// tampered\n")
	tampered, err := NewGate().Run(context.Background(), nil, GateSpec{WorkDir: dir, BaselineHashes: hashes}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if tampered.BaselineOK || tampered.Passed {
		t.Fatalf("tampered baseline content must fail, got %+v", tampered)
	}
	tamperedCheck := findCheck(t, tampered.Checks, "baseline")
	if tamperedCheck.Status != "failed" || !strings.Contains(tamperedCheck.Output, "哈希不一致") {
		t.Fatalf("unexpected tampered baseline check: %+v", tamperedCheck)
	}

	// 基线文件缺失同样失败。
	missing, err := NewGate().Run(context.Background(), nil, GateSpec{
		WorkDir:        dir,
		BaselineHashes: map[string]string{"tests/baseline/missing_test.go": hash},
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if missing.BaselineOK || !strings.Contains(findCheck(t, missing.Checks, "baseline").Output, "缺失") {
		t.Fatalf("missing baseline file must fail: %+v", missing)
	}

	// 有哈希表但无工作目录时应如实报错，不能空转通过。
	noDir, err := NewGate().Run(context.Background(), nil, GateSpec{BaselineHashes: hashes}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if noDir.BaselineOK || !strings.Contains(findCheck(t, noDir.Checks, "baseline").Output, "未提供工作目录") {
		t.Fatalf("hash check without workdir must fail: %+v", noDir)
	}
}

func TestGateVerifiedSemantics(t *testing.T) {
	// 1. 未配置且未探测到命令：Unverified 且 Passed=false、Verified=false，业务摘要明确人工验收语义。
	unverified, err := NewGate().Run(context.Background(), nil, GateSpec{SandboxID: "sbx-1"}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if unverified.Passed || unverified.Verified || unverified.FullyVerified() || !unverified.Unverified {
		t.Fatalf("unverified report semantics broken: %+v", unverified)
	}
	if !strings.Contains(unverified.BusinessSummary, "未经自动化测试验证") || !strings.Contains(unverified.BusinessSummary, "仅可人工验收") {
		t.Fatalf("unverified summary must state manual-only acceptance: %q", unverified.BusinessSummary)
	}

	// 2. 静态页面自检通过视为可验证。
	staticDir := t.TempDir()
	writeTestFile(t, staticDir, "index.html", "<!doctype html><h1>Static</h1>")
	staticReport, err := NewGate().Run(context.Background(), nil, GateSpec{WorkDir: staticDir}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !staticReport.Passed || !staticReport.Verified || !staticReport.FullyVerified() {
		t.Fatalf("static web pass should be verified: %+v", staticReport)
	}

	// 3. 构建与测试全部通过：Verified=true。
	sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm run build": {ExitCode: 0, Stdout: "built"},
		"npm test":      {ExitCode: 0, Stdout: "3 passed"},
	}}
	full, err := NewGate().Run(context.Background(), sbx, GateSpec{
		SandboxID: "sbx-1", BuildCmd: "npm run build", TestCmd: "npm test",
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !full.Passed || !full.Verified || !full.FullyVerified() {
		t.Fatalf("full pass should be verified: %+v", full)
	}

	// 4. 仅构建通过：Verified=true，但业务摘要仍如实说明未经自动化测试验证。
	buildOnly, err := NewGate().Run(context.Background(), &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm run build": {ExitCode: 0, Stdout: "built"},
	}}, GateSpec{SandboxID: "sbx-1", BuildCmd: "npm run build"}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !buildOnly.Passed || !buildOnly.Verified || buildOnly.TestOK {
		t.Fatalf("build-only semantics broken: %+v", buildOnly)
	}
	if !strings.Contains(buildOnly.BusinessSummary, "未经自动化测试验证") {
		t.Fatalf("build-only summary should note tests were not run: %q", buildOnly.BusinessSummary)
	}

	// 5. 测试失败：Passed=false、Verified=false。
	failedTest, err := NewGate().Run(context.Background(), &stubSandbox{results: map[string]*sandbox.ExecResult{
		"npm run build": {ExitCode: 0, Stdout: "built"},
		"npm test":      {ExitCode: 1, Stderr: "1 failed"},
	}}, GateSpec{SandboxID: "sbx-1", BuildCmd: "npm run build", TestCmd: "npm test"}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if failedTest.Passed || failedTest.Verified || failedTest.FullyVerified() {
		t.Fatalf("failed test must not be verified: %+v", failedTest)
	}

	// 6. nil 报告安全。
	var nilReport *GateReport
	if nilReport.FullyVerified() {
		t.Fatal("nil report must not be fully verified")
	}
	if (&GateReport{Passed: true}).FullyVerified() {
		t.Fatal("report without Verified must not be FullyVerified")
	}
}
