//go:build !nodisk && (linux || darwin || freebsd)

package main

import "chameth.com/goplum/plugins/disk"

func init() {
	plugins["disk"] = disk.Plugin{}
}
