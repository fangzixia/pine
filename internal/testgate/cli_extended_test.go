package testgate

import (
	"context"
	"strings"
	"testing"

	"matrix/internal/sandbox"
)

func TestRunCLISmokeCheckVersionSamples(t *testing.T) {
	t.Run("go cli with version success", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "go.mod", "module demo-cli\n")
		writeTestFile(t, dir, "cmd/mytool/main.go", `package main

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		println("mytool v1.2.3")
	}
}
`)
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"go run ./cmd/mytool --help":    {ExitCode: 0, Stdout: "Usage: mytool [flags]"},
			"go run ./cmd/mytool --version": {ExitCode: 0, Stdout: "mytool v1.2.3"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" {
			t.Fatalf("expected passed, got %+v", res.Check)
		}
		if len(res.Samples) != 2 {
			t.Fatalf("expected help + version samples, got %+v", res.Samples)
		}
		if res.Samples[0].Command != "go run ./cmd/mytool --help" || res.Samples[1].Command != "go run ./cmd/mytool --version" {
			t.Fatalf("unexpected sample commands: %+v", res.Samples)
		}
		if !res.Samples[1].Passed || !strings.Contains(res.Samples[1].Output, "v1.2.3") {
			t.Fatalf("version sample should capture output: %+v", res.Samples[1])
		}
		if !strings.Contains(res.Check.Output, "--version") || !strings.Contains(res.Check.Summary, "版本信息") {
			t.Fatalf("check should mention version verification: %+v", res.Check)
		}
	})

	t.Run("go cli version failure fails overall", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "go.mod", "module demo-cli\n")
		writeTestFile(t, dir, "cmd/mytool/main.go", "package main\n// supports --version flag\nfunc main() {}\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"go run ./cmd/mytool --help":    {ExitCode: 0, Stdout: "Usage: mytool"},
			"go run ./cmd/mytool --version": {ExitCode: 1, Stderr: "flag provided but not defined: -version"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "版本命令") {
			t.Fatalf("version failure must fail overall check: %+v", res.Check)
		}
		if len(res.Samples) != 2 || !res.Samples[0].Passed || res.Samples[1].Passed {
			// 第一条帮助样例应通过，第二条版本样例失败。
			t.Fatalf("unexpected samples: %+v", res.Samples)
		}
		if res.Check.Command != "go run ./cmd/mytool --version" {
			t.Fatalf("failed check should point at version command: %+v", res.Check)
		}
	})

	t.Run("go cli without version keyword runs only help", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "go.mod", "module demo-cli\n")
		writeTestFile(t, dir, "cmd/mytool/main.go", "package main\nfunc main() {}\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"go run ./cmd/mytool --help": {ExitCode: 0, Stdout: "Usage: mytool"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" || len(res.Samples) != 1 {
			t.Fatalf("expected single help sample, got %+v", res)
		}
		if len(sbx.ran) != 1 {
			t.Fatalf("should not run version command without capability: %v", sbx.ran)
		}
	})

	t.Run("node bin map picks deterministic sorted entry", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","bin":{"zeta":"bin/z.js","alpha":"bin/a.js"}}`)
		writeTestFile(t, dir, "bin/a.js", "#!/usr/bin/env node\nconsole.log('version 1.0.0');\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"node bin/a.js --help":    {ExitCode: 0, Stdout: "Usage: demo [options]"},
			"node bin/a.js --version": {ExitCode: 0, Stdout: "1.0.0"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" || len(res.Samples) != 2 {
			t.Fatalf("expected node bin help+version pass, got %+v", res)
		}
		if res.Samples[0].Command != "node bin/a.js --help" || res.Samples[1].Command != "node bin/a.js --version" {
			t.Fatalf("unexpected node commands: %+v", res.Samples)
		}
	})

	t.Run("node demo script fallback", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "package.json", `{"name":"demo","scripts":{"demo":"node scripts/demo.js"}}`)
		writeTestFile(t, dir, "scripts/demo.js", "console.log('demo v2 --version supported');\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"npm run demo -- --help":    {ExitCode: 0, Stdout: "Usage: demo"},
			"npm run demo -- --version": {ExitCode: 0, Stdout: "2.0.0"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" || len(res.Samples) != 2 {
			t.Fatalf("expected demo script samples, got %+v", res)
		}
		if res.Samples[0].Command != "npm run demo -- --help" || res.Samples[1].Command != "npm run demo -- --version" {
			t.Fatalf("unexpected demo commands: %+v", res.Samples)
		}
	})

	t.Run("python cli help and version", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "cli.py", "import argparse\nparser.add_argument('--version')\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"python cli.py --help":    {ExitCode: 0, Stdout: "usage: cli.py [-h]"},
			"python cli.py --version": {ExitCode: 0, Stdout: "cli 3.1.0"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" || len(res.Samples) != 2 {
			t.Fatalf("expected python cli samples, got %+v", res)
		}
		if res.Samples[1].Command != "python cli.py --version" {
			t.Fatalf("unexpected python version command: %+v", res.Samples)
		}
	})

	t.Run("go multi-entry prefers cmd dir with main.go", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "go.mod", "module multi-cli\n")
		writeTestFile(t, dir, "cmd/aaa-helper/helper.go", "package helper\nfunc Helper() {}\n")
		writeTestFile(t, dir, "cmd/ztool/main.go", "package main\nfunc main() {}\n")
		sbx := &stubSandbox{results: map[string]*sandbox.ExecResult{
			"go run ./cmd/ztool --help": {ExitCode: 0, Stdout: "Usage: ztool"},
		}}
		res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli", dir)
		if res.Check.Status != "passed" || len(res.Samples) != 1 || res.Samples[0].Command != "go run ./cmd/ztool --help" {
			t.Fatalf("expected entry with main.go to be selected, got %+v", res)
		}
	})

	t.Run("no entry returns skipped", func(t *testing.T) {
		dir := t.TempDir()
		res := RunCLISmokeCheck(context.Background(), &stubSandbox{}, "sbx-cli", dir)
		if res.Check.Status != "skipped" {
			t.Fatalf("expected skipped without cli entry: %+v", res.Check)
		}
		if len(res.Samples) != 0 {
			t.Fatalf("expected no samples: %+v", res.Samples)
		}
	})
}
