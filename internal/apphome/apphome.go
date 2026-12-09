// Package apphome locates this product's files. Every Selfship product keeps
// its files in its own folder under ~/.selfship; this one uses
// ~/.selfship/sship-oss.
package apphome

import (
	"os"
	"path/filepath"
)

// Root is the folder under the home directory shared by Selfship products.
const Root = ".selfship"

// Product is this product's folder under Root.
const Product = "sship-oss"

// In returns <home>/.selfship/sship-oss joined with elem.
func In(home string, elem ...string) string {
	return filepath.Join(append([]string{home, Root, Product}, elem...)...)
}

// Dir returns ~/.selfship/sship-oss joined with elem.
func Dir(elem ...string) string {
	home, _ := os.UserHomeDir()
	return In(home, elem...)
}

// RootDir returns ~/.selfship, the folder shared by Selfship products.
func RootDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, Root)
}

// InRoot returns <home>/.selfship joined with elem: files every Selfship
// product shares, such as the login.
func InRoot(home string, elem ...string) string {
	return filepath.Join(append([]string{home, Root}, elem...)...)
}
