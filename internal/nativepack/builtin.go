//go:build !hopaxis_lite

package nativepack

import "context"

const Split = false

func Configure(string, string, bool) error                       { return nil }
func Inventory() []Record                                        { return nil }
func Ready(string) bool                                          { return true }
func prepare(context.Context, PackageRequest) (Candidate, error) { return nil, Missing }
