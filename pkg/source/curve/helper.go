package curve

import (
	"errors"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func initConfig(config *Config, ethrpcClient *ethrpc.Client) error {
	var (
		mainRegistryAddress, metaRegistryAddress, metaFactoryAddress, cryptoRegistryAddress, cryptoFactoryAddress common.Address
	)
	calls := ethrpcClient.NewRequest().AddCall(&ethrpc.Call{
		ABI:    addressProviderABI,
		Target: config.AddressProvider,
		Method: addressProviderMethodGetAddress,
		Params: []any{uint256.NewInt(0)},
	}, []any{&mainRegistryAddress}).AddCall(&ethrpc.Call{
		ABI:    addressProviderABI,
		Target: config.AddressProvider,
		Method: addressProviderMethodGetAddress,
		// id 7 = MetaRegistry per Curve's AddressProvider (get_id_info(7).description
		// == "Metaregistry"). Returns the zero address on chains without one, in which
		// case base-pool resolution falls back to the pool's own base_pool() getter.
		Params: []any{uint256.NewInt(7)},
	}, []any{&metaRegistryAddress}).AddCall(&ethrpc.Call{
		ABI:    addressProviderABI,
		Target: config.AddressProvider,
		Method: addressProviderMethodGetAddress,
		Params: []any{uint256.NewInt(3)},
	}, []any{&metaFactoryAddress}).AddCall(&ethrpc.Call{
		ABI:    addressProviderABI,
		Target: config.AddressProvider,
		Method: addressProviderMethodGetAddress,
		Params: []any{uint256.NewInt(5)},
	}, []any{&cryptoRegistryAddress}).AddCall(&ethrpc.Call{
		ABI:    addressProviderABI,
		Target: config.AddressProvider,
		Method: addressProviderMethodGetAddress,
		Params: []any{uint256.NewInt(6)},
	}, []any{&cryptoFactoryAddress})

	if _, err := calls.Aggregate(); err != nil {
		logger.WithFields(logger.Fields{
			"addressProvider": config.AddressProvider,
			"error":           err,
		}).Errorf("failed to get address from address provider")
		return err
	}

	config.MainRegistryAddress = mainRegistryAddress.Hex()
	config.MetaRegistryAddress = metaRegistryAddress.Hex()
	config.MetaPoolsFactoryAddress = metaFactoryAddress.Hex()
	config.CryptoPoolsRegistryAddress = cryptoRegistryAddress.Hex()
	config.CryptoPoolsFactoryAddress = cryptoFactoryAddress.Hex()

	return nil
}

func getAPrecisions(aList, aPreciseList []*uint256.Int) ([]*uint256.Int, error) {
	var aPrecisions = make([]*uint256.Int, len(aList))
	for i := range aPrecisions {
		if aList[i] != nil && aPreciseList[i] != nil {
			if aList[i].IsZero() {
				return nil, errors.New("zero A")
			}
			aPrecisions[i] = new(uint256.Int).Div(aPreciseList[i], aList[i])
		} else if aList[i] != nil {
			aPrecisions[i] = uint256.NewInt(1)
		} else {
			return nil, errors.New("missing A data")
		}
	}

	return aPrecisions, nil
}

// extractNonZeroAddressesToStrings only uses for curve coin addresses.
// With the head of the array are a list of coin addresses, the tail of array are a list of addressZero
func extractNonZeroAddressesToStrings(addresses [8]common.Address) []string {
	var s []string
	for _, address := range addresses {
		if strings.EqualFold(address.Hex(), addressZero) {
			break
		}
		s = append(s, hexutil.Encode(address[:]))
	}
	return s
}

func convertToEtherAddress(address string, chain int) string {
	if strings.EqualFold(strings.ToLower(address), addressEther) {
		return strings.ToLower(weth9[chain])
	}

	return address
}

// precisionMultiplier returns 10**(base-decimals), or 1 when decimals exceed base. The result is read-only.
func precisionMultiplier(base uint64, decimals *uint256.Int) *uint256.Int {
	if !decimals.LtUint64(base) {
		return big256.U1
	}
	return big256.TenPow(base - decimals.Uint64())
}

func safeCastUintToString(num *uint256.Int) string {
	if num == nil {
		return zeroString
	}

	return num.String()
}

func safeCastUintToInt64(num *uint256.Int) int64 {
	if num == nil {
		return zero
	}

	return int64(num.Uint64())
}

func safeCastUintToReserve(num *uint256.Int) string {
	if num == nil {
		return zeroString
	}

	return num.String()
}
