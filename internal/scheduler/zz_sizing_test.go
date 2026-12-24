package scheduler

import "github.com/benwiebe/udb-plugin-library/types"

func (*fakeStaticBoard) Sizing() types.BoardSizing   { return types.BoardSizing{} }
func (*fakeSequenceBoard) Sizing() types.BoardSizing { return types.BoardSizing{} }
func (*fakeDynamicBoard) Sizing() types.BoardSizing  { return types.BoardSizing{} }
func (*testAlertBoard) Sizing() types.BoardSizing    { return types.BoardSizing{} }
