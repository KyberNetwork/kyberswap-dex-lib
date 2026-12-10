package shared

import (
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type (
	Rounding int
	SwapKind int
)

// ChainIDDefault is the BatchRouterMap key used when a prefix has no entry for the chain.
const ChainIDDefault valueobject.ChainID = 0

var (
	BatchRouterMap = map[string]map[valueobject.ChainID]common.Address{
		"": {
			valueobject.ChainIDArbitrumOne:     common.HexToAddress("0xaD89051bEd8d96f045E8912aE1672c6C0bF8a85E"),
			valueobject.ChainIDAvalancheCChain: common.HexToAddress("0xc9b36096f5201ea332Db35d6D195774ea0D5988f"),
			valueobject.ChainIDBase:            common.HexToAddress("0x85a80afee867aDf27B50BdB7b76DA70f1E853062"),
			valueobject.ChainIDEthereum:        common.HexToAddress("0x136f1EFcC3f8f88516B9E94110D56FDBfB1778d1"),
			valueobject.ChainIDMonad:           common.HexToAddress("0x85a80afee867aDf27B50BdB7b76DA70f1E853062"),
			valueobject.ChainIDOptimism:        common.HexToAddress("0xaD89051bEd8d96f045E8912aE1672c6C0bF8a85E"),
			valueobject.ChainIDSonic:           common.HexToAddress("0x7761659F9e9834ad367e4d25E0306ba7A4968DAf"),
			valueobject.ChainIDHyperEVM:        common.HexToAddress("0x9dd5Db2d38b50bEF682cE532bCca5DfD203915E1"),
			valueobject.ChainIDPlasma:          common.HexToAddress("0x85a80afee867aDf27B50BdB7b76DA70f1E853062"),
		},
		"coinhane": {
			valueobject.ChainIDBSC: common.HexToAddress("0xBdf45255f34B9DD3d2F9aDacc7AeB482059f1C54"),
		},
		"bush": {
			valueobject.ChainIDRobinhood: common.HexToAddress("0xfDBb603653985df584EB2a4FB33Fe66B5d41C88F"),
		},
		"frontier": {
			ChainIDDefault:              common.HexToAddress("0x7D08bc34e444848983227E266F61146A7e935A94"),
			valueobject.ChainIDBase:     common.HexToAddress("0x7D08bc34e444848983227E266F61146A7e935A94"),
			valueobject.ChainIDEthereum: common.HexToAddress("0x7D08bc34e444848983227E266F61146A7e935A94"),
			valueobject.ChainIDMonad:    common.HexToAddress("0x7D08bc34e444848983227E266F61146A7e935A94"),
		},
		// Range Pools run on a custom, non-canonical Balancer V3 deployment (like coinhane).
		// Their single-swap Router (also exposing querySwap...) is the approval/target
		// address; the "range" key matches exchange prefix "range-v3-weighted" (split on "-").
		"range": {
			valueobject.ChainIDEthereum:  common.HexToAddress("0x8726019313CD59D2e33dBE643aaC94A59D5518df"),
			valueobject.ChainIDRobinhood: common.HexToAddress("0x99E9554c0A5BA4Ac2242fff49F861cfdD60120B4"),
		},
	}
	VaultMap = map[string]common.Address{
		"":         common.HexToAddress("0xbA1333333333a1BA1108E8412f11850A5C319bA9"), // default
		"coinhane": common.HexToAddress("0xb61cb1E8EF4BB1b74bB858B8B60d82d79488F13D"),
		"bush":     common.HexToAddress("0xB055000fbE3cc9bDE7742C583a86cc6283E3fF85"), // Robinhood
		"frontier": common.HexToAddress("0xFF00009C1A83Ec25434522ef355b99e9a70000FF"),
		"range":    common.HexToAddress("0x955244EDC797A1C1b04134b600f819aC23C76081"), // Ethereum
	}
	// VaultOverrideMap overrides VaultMap's per-prefix default on chains where the
	// Vault was redeployed at a different address (e.g. Range Pools' Robinhood Vault).
	VaultOverrideMap = map[string]map[valueobject.ChainID]common.Address{
		"range": {
			valueobject.ChainIDRobinhood: common.HexToAddress("0x50A20332547453558E58afa9Ef4cF73033Ce3BE3"),
		},
	}

	AddrDummy = common.HexToAddress("0x1371783000000000000000000000000001371760")
)

const (
	RoundUp Rounding = iota
	RoundDown
)

const (
	ExactIn SwapKind = iota
	ExactOut
)

const (
	RelistInterval = 60 // relist every 60 times

	VaultMethodGetBufferAsset             = "getBufferAsset"
	VaultMethodGetHooksConfig             = "getHooksConfig"
	VaultMethodGetStaticSwapFeePercentage = "getStaticSwapFeePercentage"
	VaultMethodGetPoolData                = "getPoolData"
	VaultMethodGetVaultExtension          = "getVaultExtension"

	VaultMethodIsVaultPaused        = "isVaultPaused"
	VaultMethodIsPoolPaused         = "isPoolPaused"
	VaultMethodIsPoolInRecoveryMode = "isPoolInRecoveryMode"

	ERC4626MethodConvertToAssets = "convertToAssets"
	ERC4626MethodConvertToShares = "convertToShares"
	ERC4626MethodMaxDeposit      = "maxDeposit"
	ERC4626MethodMaxRedeem       = "maxRedeem"
)
