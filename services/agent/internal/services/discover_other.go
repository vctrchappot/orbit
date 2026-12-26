//go:build !linux

package services

import "context"

func systemUnitsNow(context.Context) ([]Unit, map[string][]Port, bool) { return nil, nil, false }
