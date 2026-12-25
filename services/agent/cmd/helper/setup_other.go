//go:build !linux && !darwin && !windows

package main

import "errors"

const serviceFile = "/etc/orbit-helper.service"

var extraFiles []string

func serviceText(string) string { return "" }
func startService() error       { return errors.New("the helper does not support this system") }
func stopService() error        { return nil }
