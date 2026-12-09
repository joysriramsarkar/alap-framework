package vm

import (
	"strings"
	"testing"
)

// nativeBuiltin fetches a registered native function and fails the test if it
// is missing or not callable.
func nativeBuiltin(t *testing.T, name string) func([]Value) (Value, error) {
	t.Helper()
	v, ok := New(nil).GetGlobal(name)
	if !ok {
		t.Fatalf("builtin %q is not registered", name)
	}
	if v.Kind != ValNativeFunc || v.NativeVal == nil {
		t.Fatalf("global %q is not a native function: %+v", name, v)
	}
	return v.NativeVal
}

func TestStrBuiltinUsesValueString(t *testing.T) {
	str := nativeBuiltin(t, "str")
	cases := []struct {
		name string
		in   Value
		want string
	}{
		{"int", IntVal(42), "42"},
		{"float", FloatVal(2.5), "2.5"},
		{"bool", True, "true"},
		{"string", StrVal("hi"), "hi"},
		{"nil", Nil, "null"},
		{"array", ArrayVal([]Value{IntVal(1), StrVal("a")}), "[1, a]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := str([]Value{tc.in})
			if err != nil {
				t.Fatalf("str(%s) error: %v", tc.name, err)
			}
			if got.Kind != ValString || got.StrVal != tc.want {
				t.Fatalf("str(%s) = %#v, want string %q", tc.name, got, tc.want)
			}
		})
	}

	if _, err := str(nil); err == nil {
		t.Fatal("str() with no arguments should fail")
	}
	if _, err := str([]Value{IntVal(1), IntVal(2)}); err == nil {
		t.Fatal("str() with two arguments should fail")
	}
}

func TestLenBuiltinSupportsStringsArraysAndMaps(t *testing.T) {
	lenFn := nativeBuiltin(t, "len")

	cases := []struct {
		name string
		in   Value
		want int64
	}{
		{"ascii string", StrVal("hello"), 5},
		{"unicode string counts runes", StrVal("héllo"), 5},
		{"emoji string counts runes", StrVal("a✅"), 2},
		{"empty string", StrVal(""), 0},
		{"array", ArrayVal([]Value{IntVal(1), IntVal(2), IntVal(3)}), 3},
		{"empty array", ArrayVal(nil), 0},
		{"object map", ObjVal(map[string]Value{"a": IntVal(1), "b": IntVal(2)}), 2},
		{"map kind", Value{Kind: ValMap, MapVal: map[string]Value{"k": Nil}}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lenFn([]Value{tc.in})
			if err != nil {
				t.Fatalf("len(%s) error: %v", tc.name, err)
			}
			if got.Kind != ValInt || got.IntVal != tc.want {
				t.Fatalf("len(%s) = %#v, want int %d", tc.name, got, tc.want)
			}
		})
	}
}

func TestLenBuiltinRejectsUnsupportedTypes(t *testing.T) {
	lenFn := nativeBuiltin(t, "len")

	unsupported := []struct {
		in   Value
		want string
	}{
		{IntVal(1), "int"},
		{True, "bool"},
		{FloatVal(1.5), "float"},
		{Nil, "nil"},
	}
	for _, tc := range unsupported {
		_, err := lenFn([]Value{tc.in})
		if err == nil {
			t.Fatalf("len(%s) should fail", tc.in.Kind)
		}
		if got := err.Error(); !strings.Contains(got, "len()") || !strings.Contains(got, tc.want) {
			t.Fatalf("len(%s) error = %q, want it to mention %q", tc.in.Kind, got, tc.want)
		}
	}

	if _, err := lenFn(nil); err == nil {
		t.Fatal("len() with no arguments should fail")
	}
}

func TestPushBuiltinIsCopyOnWrite(t *testing.T) {
	push := nativeBuiltin(t, "push")
	original := ArrayVal([]Value{IntVal(1)})

	got, err := push([]Value{original, IntVal(2)})
	if err != nil {
		t.Fatalf("push() error: %v", err)
	}
	if got.Kind != ValArray || len(got.Slice) != 2 || got.Slice[1].IntVal != 2 {
		t.Fatalf("push() = %#v, want [1, 2]", got)
	}
	if len(original.Slice) != 1 {
		t.Fatalf("push() mutated its input: %#v", original)
	}

	if _, err := push([]Value{IntVal(1), IntVal(2)}); err == nil {
		t.Fatal("push() with a non-array first argument should fail")
	}
	if _, err := push([]Value{original}); err == nil {
		t.Fatal("push() with one argument should fail")
	}
}

func TestPrintlnBuiltinWritesVMOutput(t *testing.T) {
	vm := New(nil)
	call, ok := vm.GetGlobal("println")
	if !ok || call.Kind != ValNativeFunc || call.NativeVal == nil {
		t.Fatal("println is not a registered native function")
	}
	if _, err := call.NativeVal([]Value{StrVal("hello"), IntVal(7)}); err != nil {
		t.Fatalf("println() error: %v", err)
	}
	if _, err := call.NativeVal(nil); err != nil {
		t.Fatalf("println() with no arguments error: %v", err)
	}
	if got, want := vm.Output(), "hello 7\n\n"; got != want {
		t.Fatalf("println captured output = %q, want %q", got, want)
	}
}
