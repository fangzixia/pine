package local

import "matrix/internal/sysenv"

// sanitizedEnviron 返回剥离敏感变量后的宿主环境，供本地沙箱命令继承基础运行环境（PATH/HOME 等）。
// 项目显式通过 cmdSpec.Env 注入的变量会在调用处单独追加，不受此过滤影响。
func sanitizedEnviron() []string {
	return sysenv.SanitizedEnviron()
}

func isSensitiveEnvKey(upperKey string) bool {
	return sysenv.IsSensitiveKey(upperKey)
}
