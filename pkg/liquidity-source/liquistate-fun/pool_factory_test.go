package liquistatefun

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const mainnetFactory = "0xaF1246c94E9cCd2677037FaD5c890968C1473aA0"

func mainnetConfig() *Config {
	return &Config{DexID: DexType, ChainID: 1, Factory: mainnetFactory}
}

func coinCreatedLog(t *testing.T, quoteType uint8) types.Log {
	t.Helper()
	data, err := coinCreatedEvent.Inputs.NonIndexed().Pack(quoteType, common.Address{}, uint16(200), big.NewInt(0))
	require.NoError(t, err)
	return types.Log{
		Address: common.HexToAddress(mainnetFactory),
		Topics: []common.Hash{coinCreatedEvent.ID,
			common.BytesToHash(common.HexToAddress("0x1fD2EED814c77C9aFE2735E0c681ad48356E5Fd1").Bytes()),
			common.BytesToHash(common.HexToAddress(poc).Bytes()),
			common.BytesToHash(common.HexToAddress(pocCurve).Bytes())},
		Data:        data,
		BlockNumber: 26608000,
	}
}

func TestDecodeCoinCreated(t *testing.T) {
	d := NewPoolFactoryDecoder(mainnetConfig())
	assert.Equal(t, "0x85125f4c2d2d2f750ce6966ca9321241ec79b0b42960589c1b08bfdf53712cc6", coinCreatedEvent.ID.Hex())
	assert.True(t, d.IsEventSupported(coinCreatedEvent.ID))

	p, err := d.DecodePoolCreated(coinCreatedLog(t, quoteTypeETH))
	require.NoError(t, err)
	require.NotNil(t, p)
	assert.Equal(t, pocCurve, p.Address)
	assert.Equal(t, DexType, p.Type)
	assert.Equal(t, weth, p.Tokens[0].Address)
	assert.Equal(t, poc, p.Tokens[1].Address)
	assert.EqualValues(t, 26608000, p.BlockNumber)

	p, err = d.DecodePoolCreated(coinCreatedLog(t, 1))
	require.NoError(t, err)
	assert.Nil(t, p, "USDC-quoted curves are skipped")

	other := coinCreatedLog(t, quoteTypeETH)
	other.Address = common.HexToAddress("0x0000000000000000000000000000000000000001")
	p, err = d.DecodePoolCreated(other)
	require.NoError(t, err)
	assert.Nil(t, p, "another contract's log")
}

func TestConfigValidation(t *testing.T) {
	_, err := NewPoolTracker(&Config{}, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
	_, err = NewPoolsListUpdater(&Config{Factory: "0x0000000000000000000000000000000000000000"}, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
}
