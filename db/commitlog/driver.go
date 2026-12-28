//go:build !tamago

package commitlog

import _ "modernc.org/sqlite" // registers the "sqlite" database/sql driver; it has no GOOS=tamago port
