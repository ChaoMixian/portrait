//go:build tools

package tools

import (
	_ "github.com/goreleaser/nfpm/v2/cmd/nfpm"
	_ "github.com/leaanthony/dmg/cmd/mkdmg"
	_ "github.com/tc-hib/go-winres"
)
