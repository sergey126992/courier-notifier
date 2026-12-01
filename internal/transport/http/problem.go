package http

import (
	"encoding/json"
	nethttp "net/http"

	"github.com/gin-gonic/gin"
)

// ProblemContentType — тип тела ошибки.
const ProblemContentType = "application/problem+json"

// ProblemField — нарушение одного поля запроса.
type ProblemField struct {
	// Field — имя поля или параметра.
	Field string `json:"field"`
	// Code — машинный код причины нарушения.
	Code string `json:"code"`
	// Row — номер строки набора для ошибок настроек.
	Row *int `json:"row,omitempty"`
}

// Problem — тело ошибки в формате problem+json (RFC 9457).
//
// Поля стабильны: тип, заголовок, код состояния и машинный код. Внутренние
// исключения, ответы провайдеров и персональные данные наружу не передаются.
type Problem struct {
	Type   string         `json:"type"`
	Title  string         `json:"title"`
	Status int            `json:"status"`
	Code   string         `json:"code"`
	Errors []ProblemField `json:"errors,omitempty"`
}

// fieldError собирает нарушение одного поля.
func fieldError(field, code string) ProblemField {
	return ProblemField{Field: field, Code: code}
}

// rowError собирает нарушение строки набора настроек.
func rowError(row int, field, code string) ProblemField {
	return ProblemField{Field: field, Code: code, Row: &row}
}

// respondProblem пишет ошибку единого формата.
//
// Если ответ уже записан, второй записи не происходит: ошибка обработчика
// не ломает уже отданный ответ.
func (a *api) respondProblem(c *gin.Context, code apiCode, fields ...ProblemField) {
	if c.Writer.Written() {
		return
	}

	problem := Problem{
		Type:   a.problems + "/" + string(code),
		Title:  titleOf(code),
		Status: statusOf(code),
		Code:   string(code),
		Errors: fields,
	}

	body, err := json.Marshal(problem)
	if err != nil {
		c.Status(nethttp.StatusInternalServerError)
		return
	}

	c.Data(statusOf(code), ProblemContentType, body)
}
