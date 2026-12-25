package pool

import (
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type (
	FactoryParams struct {
		EntityPool  entity.Pool
		BasePoolMap map[string]IPoolSim
		ChainID     valueobject.ChainID
		EthClient   ethereum.ContractCaller
		Opts        FactoryOpts
	}
	FactoryOpts struct {
		StaleCheck bool // whether to reject stale pools or not - route finding sets this true while indexing false
	}
	FactoryFn func(FactoryParams) (IPoolSim, error)
)

var (
	factoryMap      = make(map[string]FactoryFn, 256) // map of pool types to factory functions
	CanCalcAmountIn = make(map[string]struct{}, 256)  // map of pool types that can calculate amount in. don't modify
	UseSwapLimit    = make(map[string]struct{}, 16)   // exchanges or pool types that use swap limit. don't modify
)

// RegisterFactory registers a factory function for a pool type with factoryParams.
func RegisterFactory[P IPoolSim](poolType string, factory func(FactoryParams) (P, error)) bool {
	if factoryMap[poolType] != nil {
		panic(poolType + " pool factory already registered")
	}
	factoryMap[poolType] = func(factoryParams FactoryParams) (pool IPoolSim, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = errors.Errorf("panic: %v", r)
			}
			err = errors.WithMessagef(err, "failed to init pool %s (%s/%s)",
				factoryParams.EntityPool.Address, factoryParams.EntityPool.Exchange, poolType)
		}()
		sim, err := factory(factoryParams)
		if err != nil {
			return nil, err // a nil P in an IPoolSim is not a nil IPoolSim
		}
		return sim, nil
	}

	var zero P
	if _, exactOut := any(zero).(ICalcAmtIn); exactOut {
		CanCalcAmountIn[poolType] = struct{}{}
	}

	return true
}

func RegisterUseSwapLimit(exchange string) bool {
	UseSwapLimit[exchange] = struct{}{}
	return true
}

// UsesSwapLimit reports whether a pool draws on a shared inventory, i.e. its exchange or its
// pool type is registered via RegisterUseSwapLimit.
func UsesSwapLimit(exchange, poolType string) bool {
	if _, ok := UseSwapLimit[exchange]; ok {
		return true
	}
	_, ok := UseSwapLimit[poolType]
	return ok
}

// RegisterFactory0 registers a factory function for a pool type with no factoryParams.
// TODO: deprecate this in favor of RegisterFactory
func RegisterFactory0[P IPoolSim](poolType string, factory func(entity.Pool) (P, error)) bool {
	return RegisterFactory(poolType, func(factoryParams FactoryParams) (P, error) {
		return factory(factoryParams.EntityPool)
	})
}

// RegisterFactory1 registers a factory function for a pool type with chainID.
// TODO: deprecate this in favor of RegisterFactory
func RegisterFactory1[P IPoolSim](poolType string,
	factory func(entity.Pool, valueobject.ChainID) (P, error)) bool {
	return RegisterFactory(poolType, func(factoryParams FactoryParams) (P, error) {
		return factory(factoryParams.EntityPool, factoryParams.ChainID)
	})
}

// RegisterFactory2 registers a factory function for a pool type with chainID and ethClient.
// TODO: deprecate this in favor of RegisterFactory
func RegisterFactory2[P IPoolSim](poolType string,
	factory func(entity.Pool, valueobject.ChainID, ethereum.ContractCaller) (P, error)) bool {
	return RegisterFactory(poolType, func(factoryParams FactoryParams) (P, error) {
		return factory(factoryParams.EntityPool, factoryParams.ChainID, factoryParams.EthClient)
	})
}

// RegisterFactoryMeta registers a factory function for a meta pool type with basePoolMap.
// TODO: deprecate this in favor of RegisterFactory
func RegisterFactoryMeta[P IPoolSim](poolType string,
	factory func(entity.Pool, map[string]IPoolSim) (P, error)) bool {
	return RegisterFactory(poolType, func(factoryParams FactoryParams) (P, error) {
		return factory(factoryParams.EntityPool, factoryParams.BasePoolMap)
	})
}

// FactoryPoolSim returns the factory for a pool type, or nil for an unknown type.
func FactoryPoolSim(poolType string) FactoryFn {
	return factoryMap[poolType]
}

// QuoteTime is the snapshot time to price a quote at, or the zero time when there is none. Only
// indexing (staleCheck false) uses it: a pool whose DB row is older than the tracked state still
// quotes as of the snapshot. Route finding keeps the wall clock, so it gets the zero time and the
// simulator's own clock applies.
func QuoteTime(staleCheck bool, timestamp int64) time.Time {
	if !staleCheck && timestamp > 0 {
		return time.Unix(timestamp, 0)
	}
	return time.Time{}
}
