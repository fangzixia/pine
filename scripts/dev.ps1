# 本地开发启动脚本（Go 后端 + Vite HMR 前端）
$ErrorActionPreference = "Stop"

if (-not $env:MATRIX_DATABASE_URL) {
  $env:MATRIX_DATABASE_URL = "postgres://matrix:matrix_dev_password@127.0.0.1:5432/matrix?sslmode=disable"
}
if (-not $env:MATRIX_MASTER_KEY) {
  $env:MATRIX_MASTER_KEY = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
}
if (-not $env:MATRIX_SANDBOX_DRIVER) {
  $env:MATRIX_SANDBOX_DRIVER = "local"
}

Write-Host "==> 启动 Matrix 后端开发服务 (:8080)..." -ForegroundColor Cyan
$backend = Start-Process -FilePath "go" -ArgumentList "run", "./cmd/matrix" -PassThru -NoNewWindow

try {
  Write-Host "==> 启动 Vite 前端热更新 (:5173)..." -ForegroundColor Cyan
  npm --prefix web run dev
} finally {
  if ($backend -and -not $backend.HasExited) {
    Stop-Process -Id $backend.Id -Force
  }
}
