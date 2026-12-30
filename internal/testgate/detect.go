package testgate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"pine/internal/sandbox"
)

// isWindowsPowerShellSandbox 判断目标沙箱是否为 Windows 本机 PowerShell 5.1 环境（不支持 POSIX && 语法）。
func isWindowsPowerShellSandbox(sbx sandbox.Provider) bool {
	return runtime.GOOS == "windows" && sbx != nil && sbx.Name() == "local"
}

// detectedCommands 汇总零配置自动探测得到的依赖安装、构建、测试命令与项目类型提示。
type detectedCommands struct {
	installCmd        string
	buildCmd          string
	testCmd           string
	staticHTML        string
	staticHTMLChecked bool // 标记远程沙箱探测时已校验过静态入口页面非空
	staticHTMLValid   bool
	stackHint         string
}

// projectCandidate 表示待探测的工作区目录及其相对工作区根的 POSIX 路径。
type projectCandidate struct {
	dir string
	rel string
}

// detectedProject 表示单个目录的探测结果；workspace 标记根 package.json 是否声明了 workspaces。
type detectedProject struct {
	cmds      detectedCommands
	workspace bool
}

// 静态扫描时跳过的目录（依赖、产物、缓存与虚拟环境），避免误扫与性能爆炸。
var skippedScanDirs = map[string]struct{}{
	"node_modules": {},
	"vendor":       {},
	"dist":         {},
	"build":        {},
	"target":       {},
	"out":          {},
	"release":      {},
	"coverage":     {},
	"__pycache__":  {},
	"venv":         {},
	"tmp":          {},
	"temp":         {},
}

// makeTargetRe 匹配 Makefile 中的 build:/test: 目标行，并排除 build := 形式的变量赋值。
var makeTargetRe = regexp.MustCompile(`(?m)^(build|test)[ \t]*:([^=]|$)`)

func skipScanDir(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	_, skipped := skippedScanDirs[strings.ToLower(name)]
	return skipped
}

// workspaceCandidates 收集工作区根目录及一、二层子目录（跳过依赖与产物目录），按确定性顺序返回。
func workspaceCandidates(workDir string) []projectCandidate {
	const maxCandidates = 160
	cands := []projectCandidate{{dir: workDir, rel: "."}}
	level1, err := os.ReadDir(workDir)
	if err != nil {
		return cands
	}
	var firstLevel []string
	for _, e := range level1 {
		if !e.IsDir() || skipScanDir(e.Name()) {
			continue
		}
		rel := e.Name()
		cands = append(cands, projectCandidate{dir: filepath.Join(workDir, rel), rel: rel})
		firstLevel = append(firstLevel, rel)
	}
	for _, l1 := range firstLevel {
		if len(cands) >= maxCandidates {
			break
		}
		entries, err := os.ReadDir(filepath.Join(workDir, l1))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || skipScanDir(e.Name()) {
				continue
			}
			rel := l1 + "/" + e.Name()
			cands = append(cands, projectCandidate{dir: filepath.Join(workDir, l1, e.Name()), rel: rel})
			if len(cands) >= maxCandidates {
				break
			}
		}
	}
	return cands
}

// detectWorkspaceCommands 纯静态扫描工作区根目录及一、二层子目录，自动探测常见技术栈的安装、构建与测试命令。
// 支持 monorepo/多包子项目组合（最多 4 个子项目）、Node 多包管理器与占位测试脚本识别、Python 测试框架与依赖安装方式，
// 以及 Makefile、Maven、Gradle、.NET、PHP、Ruby、Rust 等常见工程结构；全程不执行任何外部命令。
// psMode=true 时生成兼容 Windows PowerShell 5.1 的目录切换与串行命令（避免 POSIX && 语法错误）。
func detectWorkspaceCommands(workDir string, psMode bool) detectedCommands {
	if strings.TrimSpace(workDir) == "" {
		return detectedCommands{}
	}
	candidates := workspaceCandidates(workDir)
	type entry struct {
		rel  string
		cmds detectedCommands
	}
	var entries []entry
	var rootProject *detectedProject
	for i, c := range candidates {
		proj, ok := detectDirProject(c.dir, psMode)
		if !ok {
			continue
		}
		if i == 0 && proj.workspace {
			p := proj
			rootProject = &p
		}
		entries = append(entries, entry{rel: c.rel, cmds: proj.cmds})
	}

	// 根目录本身是声明了 workspaces 的 Node 聚合项目时优先使用根命令，测试脚本缺失时从子项目补齐测试命令。
	if rootProject != nil && (rootProject.cmds.buildCmd != "" || rootProject.cmds.testCmd != "") {
		root := rootProject.cmds
		if root.testCmd == "" {
			var tests []string
			for _, e := range entries[1:] {
				if e.cmds.testCmd != "" {
					tests = appendUnique(tests, wrapDirCommand(e.rel, e.cmds.testCmd, psMode))
				}
			}
			root.testCmd = joinCommandList(tests, psMode)
		}
		root.stackHint = "Node.js / Web"
		return root
	}

	if len(entries) == 0 {
		if p := detectStaticHTML(candidates); p != "" {
			return detectedCommands{staticHTML: p, stackHint: "Static Web"}
		}
		return detectedCommands{}
	}

	// 限制参与组合的项目数量，根项目之外最多纳入 4 个子项目，避免大型仓库命令无限膨胀。
	if entries[0].rel == "." {
		if len(entries) > 5 {
			entries = entries[:5]
		}
	} else if len(entries) > 4 {
		entries = entries[:4]
	}

	var installs, builds, tests, hints []string
	for _, e := range entries {
		installs = appendUnique(installs, wrapDirCommand(e.rel, e.cmds.installCmd, psMode))
		builds = appendUnique(builds, wrapDirCommand(e.rel, e.cmds.buildCmd, psMode))
		tests = appendUnique(tests, wrapDirCommand(e.rel, e.cmds.testCmd, psMode))
		for h := range strings.SplitSeq(e.cmds.stackHint, " + ") {
			if h != "" {
				hints = appendUnique(hints, h)
			}
		}
	}
	return detectedCommands{
		installCmd: joinCommandList(installs, psMode),
		buildCmd:   joinCommandList(builds, psMode),
		testCmd:    joinCommandList(tests, psMode),
		stackHint:  strings.Join(hints, " + "),
	}
}

func wrapDirCommand(rel, cmd string, psMode bool) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	if rel == "" || rel == "." {
		return cmd
	}
	if psMode {
		escaped := strings.ReplaceAll(rel, "'", "''")
		return "Push-Location -LiteralPath '" + escaped + "'; " + cmd + "; $pineExit = $LASTEXITCODE; Pop-Location; if ($pineExit -ne 0) { exit $pineExit }"
	}
	return "cd " + rel + " && " + cmd
}

func joinCommandList(cmds []string, psMode bool) string {
	if len(cmds) == 0 {
		return ""
	}
	if !psMode {
		return strings.Join(cmds, " && ")
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return strings.Join(cmds, "; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; ")
}

func appendUnique(list []string, v string) []string {
	v = strings.TrimSpace(v)
	if v == "" || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

func joinAnd(a, b string, psMode bool) string {
	switch {
	case a == "":
		return b
	case b == "", a == b:
		return a
	case psMode:
		return a + "; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; " + b
	default:
		return a + " && " + b
	}
}

func appendHint(existing, hint string) string {
	if hint == "" {
		return existing
	}
	if existing == "" {
		return hint
	}
	for h := range strings.SplitSeq(existing, " + ") {
		if h == hint {
			return existing
		}
	}
	return existing + " + " + hint
}

// detectDirProject 探测单个目录内可识别的所有技术栈并合并命令；同一目录可同时包含多套工程（如 Go 后端 + Node 前端）。
func detectDirProject(dir string, psMode bool) (detectedProject, bool) {
	var merged detectedCommands
	workspace := false
	merge := func(c detectedCommands) {
		if c.installCmd != "" {
			merged.installCmd = joinAnd(merged.installCmd, c.installCmd, psMode)
		}
		if c.buildCmd != "" {
			merged.buildCmd = joinAnd(merged.buildCmd, c.buildCmd, psMode)
		}
		if c.testCmd != "" {
			merged.testCmd = joinAnd(merged.testCmd, c.testCmd, psMode)
		}
		for h := range strings.SplitSeq(c.stackHint, " + ") {
			merged.stackHint = appendHint(merged.stackHint, h)
		}
	}

	if node, ok := detectNodeProject(dir); ok {
		merge(node.cmds)
		workspace = node.workspace
	}
	if c, ok := detectGoProject(dir); ok {
		merge(c)
	}
	if c, ok := detectPythonProject(dir); ok {
		merge(c)
	}
	if c, ok := detectRustProject(dir); ok {
		merge(c)
	}
	if c, ok := detectMavenProject(dir); ok {
		merge(c)
	}
	if c, ok := detectGradleProject(dir); ok {
		merge(c)
	}
	if c, ok := detectDotNetProject(dir); ok {
		merge(c)
	}
	if c, ok := detectPHPProject(dir); ok {
		merge(c)
	}
	if c, ok := detectRubyProject(dir); ok {
		merge(c)
	}
	if merged.buildCmd == "" && merged.testCmd == "" {
		if c, ok := detectMakefileProject(dir); ok {
			merge(c)
		}
	}

	if merged.buildCmd == "" && merged.testCmd == "" && merged.installCmd == "" {
		return detectedProject{}, false
	}
	// 只有工作区根 Node 聚合项目允许仅产出安装命令；其余仅有安装命令而无构建/测试的目录不视为可验证项目。
	if merged.buildCmd == "" && merged.testCmd == "" && (!workspace || merged.installCmd == "") {
		return detectedProject{}, false
	}
	return detectedProject{cmds: merged, workspace: workspace}, true
}

func fileExists(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !info.IsDir()
}

func dirExists(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.IsDir()
}

func fileContains(dir, name, substr string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(raw)), strings.ToLower(substr))
}

func hasFileWithSuffix(dir string, suffixes ...string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		for _, s := range suffixes {
			if strings.HasSuffix(lower, s) {
				return true
			}
		}
	}
	return false
}

// nodePackageJSON 描述探测所需的 package.json 字段。
type nodePackageJSON struct {
	Scripts         map[string]string `json:"scripts"`
	PackageManager  string            `json:"packageManager"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	Workspaces      json.RawMessage   `json:"workspaces"`
}

func readNodePackage(dir string) (nodePackageJSON, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nodePackageJSON{}, false
	}
	var pkg nodePackageJSON
	if json.Unmarshal(raw, &pkg) != nil {
		return nodePackageJSON{}, false
	}
	return pkg, true
}

func detectNodePackageManager(dir, field string) (string, bool) {
	switch {
	case fileExists(dir, "pnpm-lock.yaml"):
		return "pnpm", true
	case fileExists(dir, "yarn.lock"):
		return "yarn", true
	case fileExists(dir, "bun.lockb") || fileExists(dir, "bun.lock"):
		return "bun", true
	case fileExists(dir, "package-lock.json") || fileExists(dir, "npm-shrinkwrap.json"):
		return "npm", true
	}
	f := strings.ToLower(strings.TrimSpace(field))
	switch {
	case strings.HasPrefix(f, "pnpm@"):
		return "pnpm", false
	case strings.HasPrefix(f, "yarn@"):
		return "yarn", false
	case strings.HasPrefix(f, "bun@"):
		return "bun", false
	}
	return "npm", false
}

func nodeBuildCommand(pm string) string {
	switch pm {
	case "pnpm":
		return "pnpm run build"
	case "yarn":
		return "yarn build"
	case "bun":
		return "bun run build"
	default:
		return "npm run build"
	}
}

func nodeTestCommand(pm string) string {
	switch pm {
	case "pnpm":
		return "pnpm test"
	case "yarn":
		return "yarn test"
	case "bun":
		return "bun run test"
	default:
		return "npm test"
	}
}

func nodeHasDependency(pkg nodePackageJSON, name string) bool {
	if _, ok := pkg.Dependencies[name]; ok {
		return true
	}
	if _, ok := pkg.DevDependencies[name]; ok {
		return true
	}
	return false
}

func hasNodeConfig(dir, base string) bool {
	for _, ext := range []string{".config.js", ".config.ts", ".config.mjs", ".config.cjs"} {
		if fileExists(dir, base+ext) {
			return true
		}
	}
	return false
}

// isPlaceholderScript 识别脚手架默认的占位脚本（如 echo "Error: no test specified" && exit 1、exit 1 等），
// 这类脚本不会执行任何真实测试，不能作为自动化测试命令。
func isPlaceholderScript(script string) bool {
	s := strings.ToLower(strings.TrimSpace(script))
	if s == "" {
		return true
	}
	if strings.Contains(s, "no test specified") {
		return true
	}
	normalized := strings.NewReplacer("&&", ";", "\r", " ", "\n", " ").Replace(s)
	for seg := range strings.SplitSeq(normalized, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "echo", "exit", "true", ":", "rem":
			continue
		default:
			return false
		}
	}
	return true
}

func detectNodeProject(dir string) (detectedProject, bool) {
	pkg, ok := readNodePackage(dir)
	if !ok {
		return detectedProject{}, false
	}
	wsRaw := strings.TrimSpace(string(pkg.Workspaces))
	workspace := wsRaw != "" && wsRaw != "null" && wsRaw != `""`

	pm, hasLock := detectNodePackageManager(dir, pkg.PackageManager)
	installCmd := ""
	// 仅在探测到对应锁文件且缺少 node_modules 时生成安装命令，避免在无依赖清单的目录上触发联网安装。
	if hasLock && !dirExists(dir, "node_modules") {
		switch pm {
		case "pnpm":
			installCmd = "pnpm install"
		case "yarn":
			installCmd = "yarn install"
		case "bun":
			installCmd = "bun install"
		default:
			// package-lock.json 场景优先 npm ci，执行失败时由 Gate.Run 回退 npm install。
			installCmd = "npm ci"
		}
	}

	var buildCmd, testCmd string
	if s := strings.TrimSpace(pkg.Scripts["build"]); s != "" && !isPlaceholderScript(s) {
		buildCmd = nodeBuildCommand(pm)
	}
	if s := strings.TrimSpace(pkg.Scripts["test"]); s != "" && !isPlaceholderScript(s) {
		testCmd = nodeTestCommand(pm)
	}
	if testCmd == "" {
		// 测试脚本缺失或为占位脚本时，仅当存在 vitest/jest 依赖或配置时回退到真实测试运行器。
		switch {
		case nodeHasDependency(pkg, "vitest") || hasNodeConfig(dir, "vitest"):
			testCmd = "npx vitest run"
		case nodeHasDependency(pkg, "jest") || hasNodeConfig(dir, "jest"):
			testCmd = "npx jest"
		}
	}

	if buildCmd == "" && testCmd == "" && (!workspace || installCmd == "") {
		return detectedProject{}, false
	}
	return detectedProject{
		cmds: detectedCommands{
			installCmd: installCmd,
			buildCmd:   buildCmd,
			testCmd:    testCmd,
			stackHint:  "Node.js / Web",
		},
		workspace: workspace,
	}, true
}

func detectGoProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "go.mod") {
		return detectedCommands{}, false
	}
	return detectedCommands{
		buildCmd:  "go build ./...",
		testCmd:   "go test ./...",
		stackHint: "Go",
	}, true
}

// hasPythonTestFiles 检查目录及其 tests/test 子目录下是否存在 test_*.py 或 *_test.py 测试文件。
func hasPythonTestFiles(dir string) bool {
	var scan func(string, int) bool
	scan = func(d string, depth int) bool {
		entries, err := os.ReadDir(d)
		if err != nil {
			return false
		}
		for _, e := range entries {
			if e.IsDir() {
				if depth > 0 && !skipScanDir(e.Name()) && scan(filepath.Join(d, e.Name()), depth-1) {
					return true
				}
				continue
			}
			name := strings.ToLower(e.Name())
			if !strings.HasSuffix(name, ".py") {
				continue
			}
			if strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py") {
				return true
			}
		}
		return false
	}
	if scan(dir, 0) {
		return true
	}
	for _, sub := range []string{"tests", "test"} {
		if info, err := os.Stat(filepath.Join(dir, sub)); err == nil && info.IsDir() {
			if scan(filepath.Join(dir, sub), 3) {
				return true
			}
		}
	}
	return false
}

func detectPythonProject(dir string) (detectedCommands, bool) {
	pyproject := fileExists(dir, "pyproject.toml")
	req := fileExists(dir, "requirements.txt")
	hasManifest := pyproject || fileExists(dir, "setup.py") || fileExists(dir, "setup.cfg") ||
		fileExists(dir, "pytest.ini") || fileExists(dir, "tox.ini") || fileExists(dir, "Pipfile") ||
		fileExists(dir, "conftest.py") || req
	if !hasManifest {
		return detectedCommands{}, false
	}

	pytestEvidence := fileExists(dir, "pytest.ini") || fileExists(dir, "tox.ini") || fileExists(dir, "conftest.py") ||
		fileContains(dir, "pyproject.toml", "pytest") || fileContains(dir, "setup.cfg", "pytest") ||
		fileContains(dir, "requirements.txt", "pytest") || fileContains(dir, "Pipfile", "pytest")
	hasTestsDir := dirExists(dir, "tests") || dirExists(dir, "test")
	testFiles := hasPythonTestFiles(dir)
	if !testFiles && (!hasTestsDir || !pytestEvidence) {
		return detectedCommands{}, false
	}

	testCmd := "python -m pytest"
	if !pytestEvidence {
		if dirExists(dir, "tests") {
			testCmd = "python -m unittest discover -s tests"
		} else {
			testCmd = "python -m unittest discover"
		}
	}

	installCmd := ""
	switch {
	case fileExists(dir, "uv.lock"):
		installCmd = "uv sync"
	case fileExists(dir, "poetry.lock") || fileContains(dir, "pyproject.toml", "[tool.poetry]"):
		installCmd = "poetry install"
	case req:
		installCmd = "pip install -r requirements.txt"
	case fileExists(dir, "Pipfile"):
		installCmd = "pipenv install"
	case pyproject && (fileContains(dir, "pyproject.toml", "[project]") || fileContains(dir, "pyproject.toml", "[build-system]")):
		installCmd = "pip install -e ."
	}

	return detectedCommands{
		installCmd: installCmd,
		testCmd:    testCmd,
		stackHint:  "Python",
	}, true
}

func detectRustProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "Cargo.toml") {
		return detectedCommands{}, false
	}
	return detectedCommands{
		buildCmd:  "cargo build",
		testCmd:   "cargo test",
		stackHint: "Rust",
	}, true
}

func detectMavenProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "pom.xml") {
		return detectedCommands{}, false
	}
	return detectedCommands{
		buildCmd:  "mvn -q -DskipTests package",
		testCmd:   "mvn test",
		stackHint: "Java (Maven)",
	}, true
}

func detectGradleProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "build.gradle") && !fileExists(dir, "build.gradle.kts") {
		return detectedCommands{}, false
	}
	var wrapper string
	switch {
	case fileExists(dir, "gradlew"):
		wrapper = "./gradlew"
	case fileExists(dir, "gradlew.bat"):
		wrapper = "gradlew.bat"
	default:
		return detectedCommands{
			buildCmd:  "gradle build",
			testCmd:   "gradle test",
			stackHint: "Java (Gradle)",
		}, true
	}
	return detectedCommands{
		buildCmd:  wrapper + " build",
		testCmd:   wrapper + " test",
		stackHint: "Java (Gradle)",
	}, true
}

func detectDotNetProject(dir string) (detectedCommands, bool) {
	if !hasFileWithSuffix(dir, ".csproj", ".sln") {
		return detectedCommands{}, false
	}
	return detectedCommands{
		buildCmd:  "dotnet build",
		testCmd:   "dotnet test",
		stackHint: ".NET",
	}, true
}

func detectPHPProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "composer.json") {
		return detectedCommands{}, false
	}
	var comp struct {
		Scripts    map[string]json.RawMessage `json:"scripts"`
		RequireDev map[string]string          `json:"require-dev"`
	}
	hasTestScript := false
	if raw, err := os.ReadFile(filepath.Join(dir, "composer.json")); err == nil && json.Unmarshal(raw, &comp) == nil {
		if v, ok := comp.Scripts["test"]; ok {
			s := strings.TrimSpace(string(v))
			hasTestScript = s != "" && s != "null" && s != `""` && s != "[]" && s != "{}"
		}
	}
	testCmd := ""
	switch {
	case hasTestScript:
		testCmd = "composer test"
	case fileExists(dir, "phpunit.xml") || fileExists(dir, "phpunit.xml.dist") ||
		fileExists(dir, filepath.Join("vendor", "bin", "phpunit")) ||
		hasStringKey(comp.RequireDev, "phpunit/phpunit"):
		testCmd = "vendor/bin/phpunit"
	}
	if testCmd == "" {
		return detectedCommands{}, false
	}
	installCmd := ""
	if !dirExists(dir, "vendor") {
		installCmd = "composer install"
	}
	return detectedCommands{installCmd: installCmd, testCmd: testCmd, stackHint: "PHP"}, true
}

func hasStringKey(m map[string]string, key string) bool {
	if m == nil {
		return false
	}
	_, ok := m[key]
	return ok
}

func detectRubyProject(dir string) (detectedCommands, bool) {
	if !fileExists(dir, "Gemfile") {
		return detectedCommands{}, false
	}
	testCmd := ""
	switch {
	case dirExists(dir, "spec") || fileContains(dir, "Gemfile", "rspec"):
		testCmd = "bundle exec rspec"
	case dirExists(dir, "test") && fileExists(dir, "Rakefile"):
		testCmd = "bundle exec rake test"
	}
	if testCmd == "" {
		return detectedCommands{}, false
	}
	return detectedCommands{installCmd: "bundle install", testCmd: testCmd, stackHint: "Ruby"}, true
}

func detectMakefileProject(dir string) (detectedCommands, bool) {
	var content string
	for _, name := range []string{"Makefile", "makefile", "GNUmakefile"} {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			content = string(raw)
			break
		}
	}
	if content == "" {
		return detectedCommands{}, false
	}
	var buildCmd, testCmd string
	for _, m := range makeTargetRe.FindAllStringSubmatch(content, -1) {
		if len(m) < 2 {
			continue
		}
		switch m[1] {
		case "build":
			buildCmd = "make build"
		case "test":
			testCmd = "make test"
		}
	}
	if buildCmd == "" && testCmd == "" {
		return detectedCommands{}, false
	}
	return detectedCommands{buildCmd: buildCmd, testCmd: testCmd, stackHint: "Makefile"}, true
}

// detectStaticHTML 在没有任何工程清单时兜底探测纯静态页面入口。
func detectStaticHTML(cands []projectCandidate) string {
	for _, c := range cands {
		for _, sub := range []string{"", "dist", "public", "build"} {
			p := filepath.Join(c.dir, sub, "index.html")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

// detectSandboxWorkspaceCommands 在 Docker 等远程沙箱内执行单次轻量扫描，将工作区前两层目录的工程清单打包到临时目录，
// 复用 detectWorkspaceCommands 的全部多栈探测规则，解决控制面无法直接读取沙箱容器内 /workspace 的问题。
func detectSandboxWorkspaceCommands(ctx context.Context, sbx sandbox.Provider, sandboxID string) detectedCommands {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return detectedCommands{}
	}
	const script = `set -e
LIST=$(mktemp)
trap 'rm -f "$LIST"' EXIT
find . -maxdepth 4 \
  \( -path '*/.git' -o -path '*/.git/*' -o -path '*/node_modules/*' -o -path '*/vendor/*' -o -path '*/target/*' -o -path '*/__pycache__/*' -o -path '*/venv/*' -o -path '*/coverage/*' \) -prune -o \
  -type f -size -262144c \( \
    -name 'package.json' -o -name 'pnpm-lock.yaml' -o -name 'yarn.lock' -o -name 'bun.lock' -o -name 'bun.lockb' -o \
    -name 'package-lock.json' -o -name 'npm-shrinkwrap.json' -o \
    -name 'vitest.config.*' -o -name 'jest.config.*' -o \
    -name 'go.mod' -o \
    -name 'pyproject.toml' -o -name 'requirements.txt' -o -name 'setup.py' -o -name 'setup.cfg' -o \
    -name 'pytest.ini' -o -name 'tox.ini' -o -name 'Pipfile' -o -name 'conftest.py' -o -name 'uv.lock' -o -name 'poetry.lock' -o \
    -name 'test_*.py' -o -name '*_test.py' -o \
    -name 'Cargo.toml' -o -name 'pom.xml' -o -name 'build.gradle' -o -name 'build.gradle.kts' -o -name 'gradlew' -o -name 'gradlew.bat' -o \
    -name '*.csproj' -o -name '*.sln' -o \
    -name 'composer.json' -o -name 'phpunit.xml' -o -name 'phpunit.xml.dist' -o \
    -name 'Gemfile' -o -name 'Rakefile' -o \
    -name 'Makefile' -o -name 'makefile' -o -name 'GNUmakefile' -o \
    -name 'index.html' \
  \) -print | sed 's|^\./||' | head -n 400 > "$LIST"
echo "===DIRS==="
find . -maxdepth 3 -type d \( -name 'node_modules' -o -name 'vendor' -o -name 'tests' -o -name 'test' -o -name 'spec' \) 2>/dev/null | sed 's|^\./||' | head -n 200
echo "===TAR==="
if [ -s "$LIST" ]; then
  tar -czf - -T "$LIST" 2>/dev/null | base64 | tr -d '\n'
fi
echo ""
`
	execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := sbx.Exec(execCtx, sandboxID, sandbox.ExecCmd{
		Command: script,
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || res == nil || res.ExitCode != 0 {
		return detectedCommands{}
	}

	tmpDir, err := os.MkdirTemp("", "pine-detect-*")
	if err != nil {
		return detectedCommands{}
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// 解析目录标记与 base64 tar.gz 载荷。
	stdout := res.Stdout
	dirsPart, tarPart, hasTar := strings.Cut(stdout, "===TAR===")
	if _, afterDirs, ok := strings.Cut(dirsPart, "===DIRS==="); ok {
		for line := range strings.SplitSeq(afterDirs, "\n") {
			rel, serr := sandbox.SafeRelPath(strings.TrimSpace(line))
			if serr != nil || rel == "" || rel == "." {
				continue
			}
			_ = os.MkdirAll(filepath.Join(tmpDir, filepath.FromSlash(rel)), 0o755)
		}
	}

	if hasTar {
		b64 := strings.TrimSpace(tarPart)
		if b64 != "" {
			rawTarGz, derr := base64.StdEncoding.DecodeString(b64)
			if derr == nil && len(rawTarGz) > 0 {
				_ = extractTarGzSafe(rawTarGz, tmpDir)
			}
		}
	}

	detected := detectWorkspaceCommands(tmpDir, false)
	if detected.staticHTML != "" {
		raw, rerr := os.ReadFile(detected.staticHTML)
		detected.staticHTMLChecked = true
		detected.staticHTMLValid = rerr == nil && len(strings.TrimSpace(string(raw))) > 0
		if rel, rerr := filepath.Rel(tmpDir, detected.staticHTML); rerr == nil {
			detected.staticHTML = filepath.ToSlash(rel)
		}
	}
	return detected
}

// extractTarGzSafe 将沙箱打包的清单 tar.gz 安全解压至临时探测目录，严防路径穿越、符号链接与超大文件。
func extractTarGzSafe(gzBytes []byte, destDir string) error {
	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	const maxFileBytes = 512 * 1024
	const maxFiles = 400
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		count++
		if count > maxFiles || hdr.Size > maxFileBytes {
			continue
		}
		rel, serr := sandbox.SafeRelPath(strings.TrimPrefix(hdr.Name, "./"))
		if serr != nil || rel == "" || rel == "." {
			continue
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(tr, maxFileBytes+1))
		if rerr != nil || len(data) > maxFileBytes {
			continue
		}
		_ = os.WriteFile(target, data, 0o600)
	}
	return nil
}
