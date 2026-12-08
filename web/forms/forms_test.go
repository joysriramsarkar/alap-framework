package forms

import "testing"

func TestCanonicalNilLangFormsValidation(t *testing.T) {
	schema := NewForm("login")
	schema.Field("email", "Email").Required().Email()
	schema.Field("name", "Name").Required().MinLength(3)
	invalid := schema.Validate(map[string]interface{}{"email": "not-an-email", "name": "x"})
	if invalid.IsValid || invalid.Errors["email"] == "" || invalid.Errors["name"] == "" {
		t.Fatalf("invalid result=%+v", invalid)
	}
	valid := schema.Validate(map[string]interface{}{"email": "nil@example.com", "name": "NilLang"})
	if !valid.IsValid {
		t.Fatalf("valid result=%+v", valid)
	}
}
