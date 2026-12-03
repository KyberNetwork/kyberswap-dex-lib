package unipoolv3

import (
	"context"
	"encoding/json"

	"github.com/ethereum/go-ethereum/rpc"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
)

// batchCaller is what the state reader needs of a node client: go-ethereum's rpc.Client has it.
type batchCaller interface {
	BatchCallContext(ctx context.Context, b []rpc.BatchElem) error
}

// batchRPC serves the state reader's JSON-RPC calls through a go-ethereum client, maxBatchCalls per batch. Each
// call keeps its own answer or error; a transport error fails the whole read.
type batchRPC struct {
	client batchCaller
}

func (b batchRPC) BatchCall(ctx context.Context, calls []tracker.Call) error {
	for start := 0; start < len(calls); start += maxBatchCalls {
		chunk := calls[start:min(start+maxBatchCalls, len(calls))]
		results := make([]json.RawMessage, len(chunk))
		elems := make([]rpc.BatchElem, len(chunk))
		for i := range chunk {
			elems[i] = rpc.BatchElem{Method: chunk[i].Method, Args: chunk[i].Params, Result: &results[i]}
		}
		if err := b.client.BatchCallContext(ctx, elems); err != nil {
			return err
		}
		for i := range chunk {
			chunk[i].Result, chunk[i].Err = results[i], elems[i].Error
		}
	}
	return nil
}
