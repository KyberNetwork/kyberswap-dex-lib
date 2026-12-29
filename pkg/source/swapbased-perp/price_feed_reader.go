package swapbasedperp

import (
	"context"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/holiman/uint256"
)

type PriceFeedReader struct {
	abi          abi.ABI
	ethrpcClient *ethrpc.Client
	log          logger.Logger
}

func NewPriceFeedReader(ethrpcClient *ethrpc.Client) *PriceFeedReader {
	return &PriceFeedReader{
		abi:          priceFeedABI,
		ethrpcClient: ethrpcClient,
		log: logger.WithFields(logger.Fields{
			"liquiditySource": DexTypeSwapBasedPerp,
			"reader":          "PriceFeedReader",
		}),
	}
}

func (r *PriceFeedReader) Read(ctx context.Context, address string, roundCount int) (*PriceFeed, error) {
	priceFeed := NewPriceFeed()

	if err := r.getLatestRoundData(ctx, address, priceFeed); err != nil {
		r.log.Errorf("error when get latest round data: %s", err)
		return nil, err
	}

	if err := r.getHistoryRoundData(ctx, address, priceFeed, roundCount); err != nil {
		r.log.Errorf("error when get history round data: %s", err)
		return nil, err
	}

	return priceFeed, nil
}

func (r *PriceFeedReader) getLatestRoundData(ctx context.Context, address string, priceFeed *PriceFeed) error {
	var latestRoundData RoundData

	rpcRequest := r.ethrpcClient.NewRequest().SetContext(ctx)

	rpcRequest.AddCall(&ethrpc.Call{
		ABI:    r.abi,
		Target: address,
		Method: priceFeedMethodLatestRoundData,
		Params: nil,
	}, []any{&latestRoundData})

	if _, err := rpcRequest.Call(); err != nil {
		return err
	}

	priceFeed.RoundID = latestRoundData.RoundId
	priceFeed.Answer = latestRoundData.Answer
	priceFeed.Answers[roundKey(latestRoundData.RoundId)] = latestRoundData.Answer

	return nil
}

func (r *PriceFeedReader) getHistoryRoundData(ctx context.Context, address string, priceFeed *PriceFeed,
	roundCount int) error {
	if roundCount < minRoundCount {
		return nil
	}

	rpcRequest := r.ethrpcClient.NewRequest().SetContext(ctx)
	roundDataList := make([]RoundData, roundCount-1)
	for i := 1; i < roundCount; i++ {
		if priceFeed.RoundID.LtUint64(uint64(i)) {
			break // no such round: the call would fail
		}
		roundID := new(uint256.Int).SubUint64(priceFeed.RoundID, uint64(i))

		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    r.abi,
			Target: address,
			Method: priceFeedMethodGetRoundData,
			Params: []any{roundID},
		}, []any{&roundDataList[i-1]})
	}

	if _, err := rpcRequest.TryAggregate(); err != nil {
		return err
	}

	for _, roundData := range roundDataList {
		priceFeed.Answers[roundKey(roundData.RoundId)] = roundData.Answer
	}

	return nil
}

// roundKey keys a failed getRoundData call, which has no round ID, as "<nil>".
func roundKey(roundID *uint256.Int) string {
	if roundID == nil {
		return "<nil>"
	}
	return roundID.String()
}
