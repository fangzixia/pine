# 本地开发启动脚本（Go 后端 + Vite HMR 前端）
$ErrorActionPreference = "Stop"

if (-not $env:PINE_DATABASE_URL) {
  $env:PINE_DATABASE_URL = "postgres://pine:pine_dev_password@127.0.0.1:5432/pine?sslmode=disable"
}
if (-not $env:PINE_MASTER_KEY) {
  $env:PINE_MASTER_KEY = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
}
if (-not $env:PINE_ENV) {
  $env:PINE_ENV = "development"
}
if (-not $env:PINE_SANDBOX_DRIVER) {
  $env:PINE_SANDBOX_DRIVER = "local"
}

Write-Host "==> 启动 Pine 后端开发服务 (:8080)..." -ForegroundColor Cyan
$backend = Start-Process -FilePath "go" -ArgumentList "run", "./cmd/pine" -PassThru -NoNewWindow

try {
  Write-Host "==> 启动 Vite 前端热更新 (:5173)..." -ForegroundColor Cyan
  npm --prefix web run dev
} finally {
  if ($backend -and -not $backend.HasExited) {
    Stop-Process -Id $backend.Id -Force
  }
}
