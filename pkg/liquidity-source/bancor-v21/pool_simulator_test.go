package bancorv21

import (
	"embed"
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

//go:embed sample_pool_data.txt
var sampleFile embed.FS

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	// Read the embedded file
	data, err := sampleFile.ReadFile("sample_pool_data.txt")
	if err != nil {
		fmt.Println("Error reading embedded file:", err)
		return
	}

	// Unmarshal the JSON data into the Pool struct
	var pool entity.Pool
	err = json.Unmarshal(data, &pool)
	if err != nil {
		fmt.Println("Error unmarshaling JSON:", err)
		return
	}
	poolSim, err := NewPoolSimulator(pool)
	assert.Nil(t, err)

	t.Run("Test rateByPath success calculate", func(t *testing.T) {
		eth := strings.ToLower("0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE")
		bnt := strings.ToLower("0x1F573D6Fb3F13d689FF844B4cE37794d79a7FF1C")
		anchor1 := strings.ToLower("0xb1CD6e4153B2a390Cf00A6556b0fC1458C4A5533")
		samplePath := []string{eth, anchor1, bnt}
		result, err := poolSim.rateByPath(samplePath, uint256.NewInt(1000))
		assert.Nil(t, err)
		assert.Equal(t, "3899370", result[1].String())
	})

	t.Run("Test rateByPath can't calc with 0 reserves of pools", func(t *testing.T) {
		samplePath := []string{
			strings.ToLower("0x4Fabb145d64652a948d72533023f6E7A623C7C53"),
			strings.ToLower("0x7b86306D72103Ccd5405DF9dBFf4B794C46EBbC9"),
			strings.ToLower("0x1F573D6Fb3F13d689FF844B4cE37794d79a7FF1C"),
			strings.ToLower("0xE6b31fB3f29fbde1b92794B0867A315Ff605A324"),
			strings.ToLower("0xB8c77482e45F1F44dE1745F52C74426C631bDD52")}
		_, err := poolSim.rateByPath(samplePath, uint256.NewInt(1000))
		assert.Equal(t, err, ErrInvalidReserve)
	})

	t.Run("Should find path successfully", func(t *testing.T) {
		path := poolSim.findPath(
			strings.ToLower("0x4Fabb145d64652a948d72533023f6E7A623C7C53"),
			strings.ToLower("0xB8c77482e45F1F44dE1745F52C74426C631bDD52"))
		assert.Nil(t, err)
		assert.Equal(t, path, []string{
			"0x4fabb145d64652a948d72533023f6e7a623c7c53",
			"0x7b86306d72103ccd5405df9dbff4b794c46ebbc9",
			"0x1f573d6fb3f13d689ff844b4ce37794d79a7ff1c",
			"0xe6b31fb3f29fbde1b92794b0867a315ff605a324",
			"0xb8c77482e45f1f44de1745f52c74426c631bdd52"})
		t.Log(path, err)
	})
}

func TestUpdateUsesIntermediateAmount(t *testing.T) {
	pair := func(a, b string) *entity.Pool {
		return &entity.Pool{Tokens: []*entity.PoolToken{{Address: a}, {Address: b}}, Reserves: entity.PoolReserves{"1000", "1000"}}
	}
	s := PoolSimulator{innerPoolByAnchor: map[string]*entity.Pool{"x": pair("a", "b"), "y": pair("b", "c")}}
	path := []string{"a", "x", "b", "y", "c"}
	amounts, err := s.rateByPath(path, uint256.NewInt(100))
	if !assert.NoError(t, err) {
		return
	}
	s.UpdateState(poolpkg.UpdateStateParams{SwapInfo: SwapInfo{ConversionPath: path, amounts: amounts}})
	assert.Equal(t, entity.PoolReserves{"1100", "910"}, s.innerPoolByAnchor["x"].Reserves)
	assert.Equal(t, entity.PoolReserves{"1090", "918"}, s.innerPoolByAnchor["y"].Reserves)
}
