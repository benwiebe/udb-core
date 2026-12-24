package plugins

import "github.com/benwiebe/udb-plugin-library/types"

func (*fakeBoard) Sizing() types.BoardSizing        { return types.BoardSizing{} }
func (*runtimeTestAlert) Sizing() types.BoardSizing { return types.BoardSizing{} }
