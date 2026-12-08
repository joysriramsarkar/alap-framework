// Package forms exposes canonical NilLang form schemas and validation for Alap
// web handlers. Alap supplies HTTP parsing; NilLang owns validation semantics.
package forms

import nilforms "github.com/joysriramsarkar/nilLang/pkg/alap/forms"

type RuleType = nilforms.RuleType
type Rule = nilforms.Rule
type FieldDef = nilforms.FieldDef
type FormSchema = nilforms.FormSchema
type ValidationResult = nilforms.ValidationResult

const (
	RuleRequired  = nilforms.RuleRequired
	RuleMin       = nilforms.RuleMin
	RuleMax       = nilforms.RuleMax
	RuleMinLength = nilforms.RuleMinLength
	RuleMaxLength = nilforms.RuleMaxLength
	RuleEmail     = nilforms.RuleEmail
	RuleRegex     = nilforms.RuleRegex
	RuleNumeric   = nilforms.RuleNumeric
	RuleDecimal   = nilforms.RuleDecimal
	RuleMoney     = nilforms.RuleMoney
	RuleCustom    = nilforms.RuleCustom
)

func NewForm(name string) *FormSchema { return nilforms.NewForm(name) }
