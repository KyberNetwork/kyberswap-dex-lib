package brownfiv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestSetAdapterPrices(t *testing.T) {
	t.Parallel()
	const blob = "504e4155"
	// Live values. WBERA is plain Pyth; HONEY is RedStone with a 7 bps conf; HYPE is Hypercore with a 1% conf.
	wbera := PriceResult{Price: 6869379, Conf: 4629, Expo: -8, PublishTime: 1798621869}
	honey := PriceResult{Price: 99924744, Conf: 69947, Expo: -8, PublishTime: 1798621852}
	hype := PriceResult{Price: 646855, Conf: 6468, Expo: -4, PublishTime: 1798621874}
	hypePyth := PriceResult{Price: 6502071827, Conf: 6373119, Expo: -8, PublishTime: 1798616140}

	apiPrice, apiConf := pythToQ64("6873121", -8), pythToQ64("6520", -8)
	for _, tc := range []struct {
		name                string
		data                []string
		adapter, underlying PriceResult // feed 1
		price, conf         *uint256.Int
		err                 error
	}{
		{"pyth feed keeps the pushed price", []string{blob, blob}, wbera, wbera, apiPrice, apiConf, nil},
		{"pyth feed never pushed on-chain", []string{blob, blob}, PriceResult{}, PriceResult{}, apiPrice, apiConf, nil},
		{"merged hermes blob", []string{blob}, wbera, wbera, apiPrice, apiConf, nil},
		{"redstone", []string{blob, ""}, honey, PriceResult{}, pythToQ64("99924744", -8), pythToQ64("69947", -8), nil},
		{"hypercore, api has pyth data", []string{blob, blob}, hype, hypePyth,
			pythToQ64("646855", -4), pythToQ64("6468", -4), nil},
		{"adapter reverts", []string{blob, blob}, PriceResult{}, hypePyth, nil, nil, ErrNoOnchainPrice},
		{"no data and no on-chain price", []string{blob, ""}, PriceResult{}, PriceResult{}, nil, nil, ErrNoOnchainPrice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := Extra{Price0: apiPrice.Clone(), Conf0: apiConf.Clone(), Price1: apiPrice.Clone(), Conf1: apiConf.Clone()}
			err := setAdapterPrices(&extra, tc.data, [2]PriceResult{wbera, tc.adapter}, [2]PriceResult{wbera, tc.underlying})
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, apiPrice, extra.Price0)
			require.Equal(t, apiConf, extra.Conf0)
			if tc.err == nil {
				require.Equal(t, tc.price, extra.Price1)
				require.Equal(t, tc.conf, extra.Conf1)
			}
		})
	}
}
