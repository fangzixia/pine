# 构建前后端一体化产物（先编译 Lit 3 前端再嵌入 Go 1.27 二进制）
$ErrorActionPreference = "Stop"

Write-Host "==> 构建 Lit 3 前端 (web/dist)..." -ForegroundColor Cyan
npm --prefix web run build
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

New-Item -ItemType Directory -Force -Path "bin" | Out-Null

Write-Host "==> 编译主控制面 (bin/matrix.exe)..." -ForegroundColor Cyan
go build -o bin/matrix.exe ./cmd/matrix
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> 编译蓝绿发布守卫 (bin/deployer.exe)..." -ForegroundColor Cyan
go build -o bin/deployer.exe ./cmd/deployer
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> 构建完成！" -ForegroundColor Green
