package shared

import (
	"bytes"
	"context"
	"maps"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils/klog"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// A Frontier rate provider answers getRate() with the swap-time rate only when msg.sender is the
// Vault and the Vault's reentrancy guard is entered. A refresh therefore runs the Vault under
// VaultStub.sol (compiled in abis/VaultStub.bin), so the Vault's own getters compute the token rates and
// live balances a swap gets.
//
// The stub answers reentrancyGuardEntered() with true and vaultStubProbe(), a selector the Vault
// does not have, with bytes32("KyberSwapVaultStub"). Every other call is delegatecalled to the Vault's own
// extension, as the Vault's fallback does, so storage and address stay the Vault's.
const (
	VaultStubMethod = "vaultStubProbe"

	VaultStubExtensionPlaceholder = "0x1234567890AbcdEF1234567890aBcdef12345678" // VaultStub.sol's EXTENSION
	vaultStubMagicText            = "KyberSwapVaultStub"
)

var (
	vaultStubTemplate = common.FromHex(vaultStubRuntimeHex)
	// vaultStubMagic is bytes32("KyberSwapVaultStub") as VaultStub.sol returns it: right-padded.
	vaultStubMagic = common.BytesToHash(common.RightPadBytes([]byte(vaultStubMagicText), 32))

	errVaultStubTemplate = errors.New("the embedded Vault stub does not hold its extension placeholder once")
)

// vaultStubCode is the stub's runtime code bound to the Vault's extension.
func vaultStubCode(extension common.Address) ([]byte, error) {
	i := bytes.Index(vaultStubTemplate, common.HexToAddress(VaultStubExtensionPlaceholder).Bytes())
	if i < 0 || bytes.Contains(vaultStubTemplate[i+1:], common.HexToAddress(VaultStubExtensionPlaceholder).Bytes()) {
		return nil, errVaultStubTemplate
	}
	code := common.CopyBytes(vaultStubTemplate)
	copy(code[i:], extension.Bytes())
	return code, nil
}

// VaultStub reads Frontier pools with the rate the Vault applies mid-swap. A nil *VaultStub belongs
// to an exchange whose rate providers answer every caller the same, which is read as today.
type VaultStub struct {
	vault common.Address

	mu   sync.Mutex
	code []byte // nil until the Vault's extension has been read
}

// NewVaultStub returns nil unless the exchange is a Frontier exchange.
func NewVaultStub(chainID valueobject.ChainID, exchange string) *VaultStub {
	if prefix, _, _ := strings.Cut(exchange, "-"); prefix != "frontier" {
		return nil
	}
	return &VaultStub{vault: Vault(chainID, exchange)}
}

// TryBlockAndAggregate runs the refresh under the Vault stub. A failed read is retried once under
// the stub, then once without it: if the plain read succeeds the node rejects code overrides and
// quoted is false, so the pool is stored unquotable; if it also fails the error is returned and the
// caller keeps the pool's last good state. quoted is also false when the node answered but ignored
// the override: the pool then holds its static rates and must not be quoted.
func (s *VaultStub) TryBlockAndAggregate(
	ctx context.Context,
	client *ethrpc.Client,
	req *ethrpc.Request,
	overrides map[common.Address]gethclient.OverrideAccount,
) (res *ethrpc.Response, quoted bool, err error) {
	var probe [32]byte
	s.AddProbe(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, &probe)
	if err := s.SetOverrides(ctx, client, req, overrides); err != nil {
		return nil, false, err
	}
	if res, err = req.TryBlockAndAggregate(); err == nil {
		return res, s.Quoted(ctx, &probe), nil
	}
	if s == nil {
		return res, false, err
	}
	if res, err = req.TryBlockAndAggregate(); err == nil {
		return res, s.Quoted(ctx, &probe), nil
	}
	req.SetOverrides(overrides)
	if res, err = req.TryBlockAndAggregate(); err != nil {
		return res, false, err
	}
	klog.WithFields(ctx, klog.Fields{"vault": s.vault}).
		Warn("the node rejects the Vault code override, the pool is not quoted")
	return res, false, nil
}

// AddProbe adds to a refresh the call that tells the Vault stub from the Vault's own code; its
// answer is read with Quoted. A nil stub adds nothing, so the request stays as it was built.
func (s *VaultStub) AddProbe(add func(*ethrpc.Call, []any), answer *[32]byte) {
	if s == nil {
		return
	}
	add(&ethrpc.Call{ABI: VaultStubABI, Target: s.vault.Hex(), Method: VaultStubMethod}, []any{answer})
}

// Quoted reports whether the Vault stub answered its probe. A node that accepts the request but
// ignores the code override answers with a revert, and the pool is read with its static rates.
func (s *VaultStub) Quoted(ctx context.Context, answer *[32]byte) bool {
	if s == nil || *answer == vaultStubMagic {
		return true
	}
	klog.WithFields(ctx, klog.Fields{"vault": s.vault}).
		Warn("the Vault code override was ignored, the pool is not quoted")
	return false
}

// SetOverrides makes a request built by the caller read the Vault through the stub. A failure to
// read the Vault's extension is returned: the refresh must fail, not read the pool's static rates.
func (s *VaultStub) SetOverrides(
	ctx context.Context,
	client *ethrpc.Client,
	req *ethrpc.Request,
	overrides map[common.Address]gethclient.OverrideAccount,
) error {
	if s == nil {
		return nil
	}
	if err := s.readExtension(ctx, client); err != nil {
		return errors.WithMessage(err, "failed to read the Vault extension")
	}
	merged := make(map[common.Address]gethclient.OverrideAccount, len(overrides)+1)
	maps.Copy(merged, overrides)
	vaultOverride := merged[s.vault]
	vaultOverride.Code = s.code
	merged[s.vault] = vaultOverride
	req.SetOverrides(merged)
	return nil
}

func (s *VaultStub) readExtension(ctx context.Context, client *ethrpc.Client) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code != nil {
		return nil
	}
	data, err := VaultExplorerABI.Pack(VaultMethodGetVaultExtension)
	if err != nil {
		return err
	}
	out, err := client.GetETHClient().CallContract(ctx, ethereum.CallMsg{To: &s.vault, Data: data}, nil)
	if err != nil {
		return err
	}
	var extension common.Address
	if err := VaultExplorerABI.UnpackIntoInterface(&extension, VaultMethodGetVaultExtension, out); err != nil {
		return err
	}
	code, err := vaultStubCode(extension)
	if err != nil {
		return err
	}
	s.code = code
	return nil
}

// Unread reports whether a batched refresh came back without the pool data, which a transient batch
// error and a node that rejects the Vault code override both leave behind. The refresh must then be
// rerun outside the batch, where the stub's retry policy tells the two apart.
func (s *VaultStub) Unread(res *RpcResult) bool {
	return s != nil && len(res.PoolData.Tokens) == 0
}

// Unquotable zeroes a pool's reserves, for a refresh that must not be quoted. The refresh's block
// and time are recorded, as buildPoolState does, so the disable is not dropped as stale.
func Unquotable(p entity.Pool, blockNumber *big.Int) entity.Pool {
	if blockNumber != nil {
		p.BlockNumber = blockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	p.Reserves = lo.Map(p.Reserves, func(_ string, _ int) string { return "0" })
	return p
}
