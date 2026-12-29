//go:build !linux

package main

import "errors"

func enroll(string, string, string, []string) error { return errors.New("enroll is for Linux") }
func leave() error                                  { return errors.New("leave is for Linux") }
func update() error                                 { return errors.New("update is for Linux") }
func writeUnit() error                              { return errors.New("write-unit is for Linux") }
