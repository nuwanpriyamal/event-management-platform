package app

import (
	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
)

// goqu is used where SQL shape depends on input (partial updates, optional
// filters); fixed queries stay as plain SQL, which reads better in review.

func goquLit(sql string) exp.LiteralExpression { return goqu.L(sql) }

func goquEx(col string, v any) exp.Ex { return goqu.Ex{col: v} }
