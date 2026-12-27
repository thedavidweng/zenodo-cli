package output

import (
	"fmt"

	"github.com/thedavidweng/zenodo-cli/internal/model"
)

func CategoryForCode(code string) string {
	return model.LookupErrorSpec(code).Category
}

func Errorf(code, format string, args ...any) model.ErrorBody {
	spec := model.LookupErrorSpec(code)
	return model.ErrorBody{
		Code:      code,
		Message:   fmt.Sprintf(format, args...),
		Category:  spec.Category,
		Retryable: spec.Retryable,
	}
}

func ErrorWithDetails(code, message string, details map[string]any) model.ErrorBody {
	spec := model.LookupErrorSpec(code)
	return model.ErrorBody{
		Code:      code,
		Message:   message,
		Category:  spec.Category,
		Retryable: spec.Retryable,
		Details:   details,
	}
}
