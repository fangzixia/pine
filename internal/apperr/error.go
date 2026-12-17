// Package apperr 定义全站统一的结构化领域错误类型，用于映射标准 REST 错误响应。
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// AppError 表示带业务错误码与 HTTP 状态码的结构化应用错误。
type AppError struct {
	Code       string `json:"code"`              // 机器可读业务错误码
	HTTPStatus int    `json:"-"`                 // 对应的 HTTP 状态码
	Message    string `json:"message"`           // 面向用户的中文错误提示
	Details    any    `json:"details,omitempty"` // 可选字段级校验详情
	Err        error  `json:"-"`                 // 底层错误链
}

// Error 实现标准 error 接口。
func (e *AppError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s (%v)", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap 返回底层错误以支持 errors.Is / errors.AsType。
func (e *AppError) Unwrap() error {
	return e.Err
}

// New 构造一个新的结构化领域错误。
func New(status int, code, message string) *AppError {
	return &AppError{
		Code:       code,
		HTTPStatus: status,
		Message:    message,
	}
}

// Wrap 包装底层错误并附带结构化错误码与用户提示。
func Wrap(status int, code, message string, err error) *AppError {
	return &AppError{
		Code:       code,
		HTTPStatus: status,
		Message:    message,
		Err:        err,
	}
}

// WithDetails 为校验失败等错误附加字段级详情。
func (e *AppError) WithDetails(details any) *AppError {
	e.Details = details
	return e
}

// BadRequest 构造 400 请求参数错误。
func BadRequest(code, message string) *AppError {
	return New(http.StatusBadRequest, code, message)
}

// Unauthorized 构造 401 未认证错误。
func Unauthorized(message string) *AppError {
	return New(http.StatusUnauthorized, "UNAUTHORIZED", message)
}

// Forbidden 构造 403 无权限错误。
func Forbidden(message string) *AppError {
	return New(http.StatusForbidden, "FORBIDDEN", message)
}

// NotFound 构造 404 资源不存在错误。
func NotFound(message string) *AppError {
	return New(http.StatusNotFound, "NOT_FOUND", message)
}

// Conflict 构造 409 状态冲突错误。
func Conflict(code, message string) *AppError {
	return New(http.StatusConflict, code, message)
}

// Validation 构造 422 表单字段校验错误。
func Validation(message string, fields map[string]string) *AppError {
	return New(http.StatusUnprocessableEntity, "VALIDATION_ERROR", message).WithDetails(fields)
}

// AsAppError 使用 Go 1.27 errors.AsType 从错误链中提取 AppError。
func AsAppError(err error) (*AppError, bool) {
	if err == nil {
		return nil, false
	}
	if appErr, ok := errors.AsType[*AppError](err); ok {
		return appErr, true
	}
	return nil, false
}
