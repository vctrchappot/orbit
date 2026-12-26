//go:build !linux && !darwin && !windows

package services

import "context"

func systemUnitsNow(context.Context) ([]Unit, map[string][]Port, bool) { return nil, nil, false }
