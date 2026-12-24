package main

import "github.com/benwiebe/udb-plugin-library/types"

func (*alertFixtureBoard) Sizing() types.BoardSizing { return types.BoardSizing{} }
func (*liveBoardFixture) Sizing() types.BoardSizing  { return types.BoardSizing{} }
func (*recoveringBoard) Sizing() types.BoardSizing   { return types.BoardSizing{} }
