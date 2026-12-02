//go:build !aspell || !cgo

package builtins

func aspellProvider() BuiltinFunc { return nil }
