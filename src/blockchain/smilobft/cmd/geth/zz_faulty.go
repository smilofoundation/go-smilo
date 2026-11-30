//go:build faulty
// +build faulty

// Byzantine behaviour switch used by the regression tests. The file name keeps its
// init() running after the one of main.go, which sets app.Flags and app.Before.

package main

import (
	"gopkg.in/urfave/cli.v1"

	"go-smilo/src/blockchain/smilobft/consensus/sport/smilobftcore"
)

var smilobftFaultyModeFlag = cli.Uint64Flag{
	Name:  "smilobft.faultymode",
	Usage: "TEST BUILDS ONLY: byzantine behaviour (0=off, 1=random, 2=no broadcast, 3=wrong message, 4=bad signature, 5=always propose, 6=always round change, 7=bad block)",
}

func init() {
	app.Flags = append(app.Flags, smilobftFaultyModeFlag)

	before := app.Before
	app.Before = func(ctx *cli.Context) error {
		if err := smilobftcore.SetFaultyMode(ctx.GlobalUint64(smilobftFaultyModeFlag.Name)); err != nil {
			return err
		}
		return before(ctx)
	}
}
