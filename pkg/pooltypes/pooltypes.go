package pooltypes

import (
	prop1010 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/1010-prop"
	oneinchaqua "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/1inch/aqua"
	lo1inch "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/1inch/lo"
	aavev3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/aave-v3"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/aave-v3/lazy"
	algebraintegral "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/integral"
	algebrav1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/v1"
	altfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/alt-fun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ambient"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ammalgam"
	angletransmuter "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/angle-transmuter"
	arberaden "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/arbera/den"
	arberazap "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/arbera/zap"
	arcadecurve "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/arcade/curve"
	arenabc "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/arena-bc"
	balancerv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v1"
	balancerv2composablestable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/composable-stable"
	balancerv2stable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/stable"
	balancerv2weighted "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/weighted"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/weighted/lazy"
	balancerv3eclp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp/lazy"
	balancerv3quantamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/quant-amm"
	balancerv3stable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/stable"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/stable/lazy"
	balancerv3weighted "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/weighted"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/weighted/lazy"
	bancorv21 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bancor-v21"
	bancorv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bancor-v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/baseline"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bedrock/unibtc"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bedrock/unieth"
	beetsss "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/beets-ss"
	biconomyprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/biconomy-prop"
	boltprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bolt-prop"
	bouncetech "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bounce-tech"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/brownfi"
	btrprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/btr-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/caliberprop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/canonic"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/cap/cusd"
	capricornpamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/capricorn-pamm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/carbon"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clear"
	clearv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clear/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clipper"
	cloberob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clober-ob"
	compoundv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/compound/v2"
	compoundv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/compound/v3"
	crystalob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/crystal-ob"
	curvelending "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/lending"
	curvellamma "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/llamma"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain/lazy"
	curvestablemetang "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/stable-meta-ng"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/stable-meta-ng/lazy"
	curvestableng "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/stable-ng"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/stable-ng/lazy"
	curvetricryptong "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/tricrypto-ng"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/tricrypto-ng/lazy"
	curvetwocryptong "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/twocrypto-ng"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/twocrypto-ng/lazy"
	daiusds "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dai-usds"
	daikonprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/daikon-prop"
	deepstateob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/deepstate-ob"
	deltaswapv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/deltaswap-v1"
	dodoclassical "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/classical"
	dododpp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/dpp"
	dododsp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/dsp"
	dododvm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/dvm"
	dodogsp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/gsp"
	dollarstore "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dollarstore"
	doppleramm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/doppler-amm"
	efficientprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/efficient-prop"
	efraprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/efra-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo"
	ekubov3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/elfomofi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc4626"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc4626/lazy"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc7575"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ethena/susde"
	ethervista "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ether-vista"
	etherfiebtc "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/ebtc"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/eeth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/liquid"
	etherfiredemption "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/redemption"
	etherfivampire "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/vampire"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/weeth"
	eulerswapv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/v1"
	eulerswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/v2"
	everlongflamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/everlong/flamm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/feltir"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/flap"
	flowstatec1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/flowstate-c1"
	fluidDexLite "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-lite"
	fluidDexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1/lazy"
	dexv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-v2"
	fluidVaultT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/vault-t1"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/vault-t1/lazy"
	flywheelfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/flywheel-fun"
	forteamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/forte-amm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/frax/frxusd"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/frax/sfrxeth"
	sfrxethconvertor "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/frax/sfrxeth-convertor"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fxsave"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gblin"
	genericarm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/generic-arm"
	genericsimplerate "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/generic-simple-rate"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ghost"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gohm"
	gsm4626 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gsm-4626"
	gyro2clp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/2clp"
	gyro3clp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/3clp"
	gyroeclp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/eclp"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/eclp/lazy"
	hiddenocean "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/hidden-ocean"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/honey"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/hyeth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/hyperamm"
	ilyrislb "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ilyris-lb"
	infinifi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/infinifi/gateway"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/infinitypools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/integral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kelp/rseth"
	rsethl2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kelp/rseth-l2"
	kipseliprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kipseli/prop"
	kuruob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kuru-ob"
	kuruobv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kuru-ob/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/lfj/poe"
	limitorder "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/limit-order"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/liquidcore"
	liquidfiprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/liquidfi-prop"
	liquidityparty "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/liquidity-party"
	listastake "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/lista/stake"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/litepsm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/lunarbase"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/lunya"
	lunyafun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/lunya-fun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/machima"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/maker/savingsdai"
	skypsm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/maker/sky-psm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mantle/cmeth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mantle/meth"
	maplesyrup "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/maple-syrup"
	maverickv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/maverick/v1"
	maverickv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/maverick/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mento"
	metricpropamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/metric-propamm"
	metronomeswap "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/metronome/swap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/midas"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mimswap"
	miromigrator "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/miro-migrator"
	mkrsky "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mkr-sky"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/monolith"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/mooniswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nabla"
	nadfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nad-fun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nadswap"
	nativeob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/native-ob"
	nativev3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/native/v3"
	nemoprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nemo-prop"
	netstaking "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/net-staking"
	nightlyprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nightly-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nomiswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/obric"
	ondousdy "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ondo-usdy"
	oortprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/oort-prop"
	overnightusdp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/overnight-usdp"
	pancakeinfinitybin "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/bin"
	pancakeinfinitycl "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	pancakestable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pandafun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/parityprop"
	ponsv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pons-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/primeeth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/printr"
	prmfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/prm-fun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/puffer/pufeth"
	quartzbackstop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/quartz-backstop"
	rangev3weighted "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/range/weighted"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/range/weighted/lazy"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/renzo/ezeth"
	rhammprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/rhamm-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ringswap"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ringswap/lazy"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/rocketpool/reth"
	saturnusdat "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/saturn-usdat"
	slyngfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/slyng-fun"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/smardex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/smoothy"
	solidlyv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/solidly-v2"
	someswapv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/someswap/v1"
	someswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/someswap/v2"
	spirehypercoreprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/spire-hypercore-prop"
	spireprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/spire-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/staderethx"
	stonkbrokersfunv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/stonkbrokers-fun/v2"
	swapxv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/swap-x-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/swell/rsweth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/swell/sweth"
	syncswapv2aqua "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/syncswapv2/aqua"
	syncswapv2classic "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/syncswapv2/classic"
	syncswapv2stable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/syncswapv2/stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/synthereum"
	syntropiaprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/syntropia-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/tessera"
	thogprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/thog-prop"
	tidefiprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/tidefi-prop"
	umbraedamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/umbrae/damm"
	umbraedlmm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/umbrae/dlmm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool"
	unipoolv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3"
	uniswaplo "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/lo"
	uniswapv1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v1"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/evplusai"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/inverse"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/reafund"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/ticker-dualpool"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/ticker-meme-v4"
	_ "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/volatile"
	upshiftusdf "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/upshift-usdf"
	upshiftvaultv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/upshift-vaultv2"
	uscoreprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uscore-prop"
	usd_ai "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/usd-ai"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/usd0pp"
	valantisstex "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/valantis-stex"
	velocorev2cpmm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/cpmm"
	velocorev2wombatstable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/wombat-stable"
	velodrome "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v1"
	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"
	virtualfun "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/virtual-fun/v1"
	virtualfunv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/virtual-fun/v2"
	wasabiprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/wasabi-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/wcm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/whlp"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/wildcard"
	woofiv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/woofi-v2"
	woofiv21 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/woofi-v21"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/xsolvbtc"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/biswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/camelot"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/dmm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/elastic"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/equalizer"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/fraxswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/fulcrom"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/fxdx"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/gmx"
	gmxglp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/gmx-glp"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/ironstable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap"
	kokonutcrypto "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/kokonut-crypto"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/lido"
	lidosteth "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/lido-steth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/liquiditybookv20"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/liquiditybookv21"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/madmex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/makerpsm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/mantisswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/metavault"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/muteswitch"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/nerve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/oneswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/platypus"
	polmatic "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pol-matic"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/polydex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/quickperps"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/saddle"
	swapbasedperp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/swapbased-perp"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/synthetix"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/uniswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/usdfi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/velocimeter"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/vooi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/wombat"
	zkerafinance "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/zkera-finance"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Types struct {
	CurveBase                  string
	CurvePlainOracle           string
	CurveMeta                  string
	CurveAave                  string
	CurveCompound              string
	CurveLending               string
	CurveTricrypto             string
	CurveTwo                   string
	Uni                        string
	UniswapV3                  string
	Biswap                     string
	Polydex                    string
	Dmm                        string
	Elastic                    string
	Saddle                     string
	Nerve                      string
	OneSwap                    string
	IronStable                 string
	DodoClassical              string
	DodoVendingMachine         string
	DodoStablePool             string
	DodoPrivatePool            string
	DodoGasSavingPool          string
	Velodrome                  string
	VelodromeV2                string
	Velocimeter                string
	RamsesV2                   string
	RangeV3Weighted            string
	PlatypusBase               string
	PlatypusPure               string
	PlatypusAvax               string
	WombatMain                 string
	WombatLsd                  string
	GMX                        string
	GMXGLP                     string
	MakerPSM                   string
	Synthetix                  string
	MadMex                     string
	Metavault                  string
	Lido                       string
	LidoStEth                  string
	LimitOrder                 string
	Fraxswap                   string
	Camelot                    string
	MuteSwitch                 string
	SyncSwapClassic            string
	SyncSwapStable             string
	SyncSwapV2Classic          string
	SyncSwapV2Stable           string
	SyncSwapV2Aqua             string
	PancakeV3                  string
	PancakeInfinityCL          string
	PancakeInfinityBin         string
	PancakeStable              string
	LiquidFiProp               string
	MaverickV1                 string
	AlgebraV1                  string
	IZiSwap                    string
	WCM                        string
	WooFiV2                    string
	WooFiV21                   string
	Equalizer                  string
	SwapBasedPerp              string
	USDFi                      string
	MantisSwap                 string
	Vooi                       string
	PolMatic                   string
	KokonutCrypto              string
	LiquidityBookV21           string
	LiquidityBookV20           string
	Smardex                    string
	IlyrisLB                   string
	Integral                   string
	Fxdx                       string
	UniPool                    string
	UniPoolV3                  string
	UniswapV1                  string
	UniswapV2                  string
	QuickPerps                 string
	BalancerV1                 string
	BalancerV2ComposableStable string
	BalancerV2Stable           string
	BalancerV2Weighted         string
	BalancerV3ECLP             string
	BalancerV3QuantAMM         string
	BalancerV3Stable           string
	BalancerV3Weighted         string
	VelocoreV2CPMM             string
	VelocoreV2WombatStable     string
	Fulcrom                    string
	SolidlyV2                  string
	SolidlyV3                  string
	Gyroscope2CLP              string
	Gyroscope3CLP              string
	GyroscopeECLP              string
	ZkEraFinance               string
	SwaapV2                    string
	EtherfiEETH                string
	EtherfiWEETH               string
	SwellSWETH                 string
	SwellRSWETH                string
	BedrockUniETH              string
	BedrockUniBTC              string
	PufferPufETH               string
	BancorV21                  string
	BancorV3                   string
	CurveStablePlain           string
	CurveStableNg              string
	CurveStableMetaNg          string
	CurveTriCryptoNg           string
	CurveTwoCryptoNg           string
	CurveLlamma                string
	KelpRSETH                  string
	KelpRSETHL2                string
	RocketPoolRETH             string
	EthenaSusde                string
	MakerSavingsDai            string
	HashflowV3                 string
	NomiSwapStable             string
	NativeV3                   string
	RenzoEZETH                 string
	Slipstream                 string
	NuriV2                     string
	EtherVista                 string
	MkrSky                     string
	DaiUsds                    string
	SaturnUsdat                string
	DeepstateOb                string
	UsdAi                      string
	Ambient                    string
	MaverickV2                 string
	LitePSM                    string
	Usd0PP                     string
	UpshiftUsdf                string
	UpshiftVaultV2             string
	Bebop                      string
	Dexalot                    string
	GenericSimpleRate          string
	ListaStake                 string
	RingSwap                   string
	PrimeETH                   string
	CaliberProp                string
	StaderETHx                 string
	Feltir                     string
	Flap                       string
	FlowstateC1                string
	FluidVaultT1               string
	FluidDexT1                 string
	FluidDexLite               string
	CmETH                      string
	MantleETH                  string
	OndoUSDY                   string
	Baseline                   string
	Clear                      string
	ClearV2                    string
	Clipper                    string
	DeltaSwapV1                string
	Ammalgam                   string
	SfrxETH                    string
	SfrxETHConvertor           string
	EtherfiVampire             string
	AlgebraIntegral            string
	LO1inch                    string
	VirtualFun                 string
	VirtualFunV2               string
	BeetsSS                    string
	SwapXV2                    string
	EtherFieBTC                string
	UniswapV4                  string
	OvernightUsdp              string
	SkyPSM                     string
	Honey                      string
	PandaFun                   string
	PonsV2                     string
	Ekubo                      string
	EkuboV3                    string
	ERC4626                    string
	ERC7575                    string
	HiddenOcean                string
	HyETH                      string
	HyperAMM                   string
	Ghost                      string
	MimSwap                    string
	Monolith                   string
	Mooniswap                  string
	InfinityPools              string
	Brownfi                    string
	KyberPMM                   string
	Pmm1                       string
	Pmm2                       string
	Pmm3                       string
	UniswapLO                  string
	EulerSwap                  string
	EulerSwapV2                string
	AaveV3                     string
	CompoundV2                 string
	CompoundV3                 string
	AngleTransmuter            string
	Synthereum                 string
	GenericArm                 string
	GOHM                       string
	ArcadeFun                  string
	ArenaBC                    string
	XsolvBTC                   string
	Mento                      string
	Midas                      string
	MiroMigrator               string
	ArberaDen                  string
	CUSD                       string
	ArberaZap                  string
	MapleSyrup                 string
	Gsm4626                    string
	NadFun                     string
	NadSwap                    string
	CloberOB                   string
	CrystalOB                  string
	NativeOB                   string
	FluidDexV2                 string
	Wildcard                   string
	ValantisStex               string
	Infinifi                   string
	Nabla                      string
	Tessera                    string
	ThogProp                   string
	NemoProp                   string
	TideFiProp                 string
	UmbraeDamm                 string
	UmbraeDlmm                 string
	LiquidCore                 string
	USCoreProp                 string
	SpireHyperCoreProp         string
	LiquidityParty             string
	LunarBase                  string
	FrxUSD                     string
	Elfomofi                   string
	EtherfiLiquid              string
	Smoothy                    string
	Carbon                     string
	MetricPropAMM              string
	KipseliProp                string
	SomeswapV1                 string
	SomeswapV2                 string
	SpireProp                  string
	WasabiProp                 string
	Whlp                       string
	Obric                      string
	Printr                     string
	PrmFun                     string
	Poe                        string
	Canonic                    string
	Fermi                      string
	CapricornPamm              string
	BounceTech                 string
	AltFun                     string
	FlywheelFun                string
	ForteAMM                   string
	DollarStore                string
	FxSave                     string
	Prop1010                   string
	OneInchAqua                string
	DopplerAMM                 string
	BiconomyProp               string
	DaikonProp                 string
	EfraProp                   string
	SyntropiaProp              string
	RhammProp                  string
	BoltProp                   string
	FermiProp                  string
	Machima                    string
	MetronomeSwap              string
	FluxProp                   string
	ParityProp                 string
	StonkbrokersFunV2          string
	Lunya                      string
	LunyaFun                   string
	SlyngFun                   string
	NetStaking                 string
	Gblin                      string
	EverlongFlamm              string
	EfficientProp              string
	BTRProp                    string
	KuruOB                     string
	KuruOBV2                   string
	NightlyProp                string
	QuartzBackstop             string
	EtherfiRedemption          string
	OortProp                   string
}

var (
	// PoolTypes is a list of supported pool types.
	PoolTypes = Types{
		CurveBase:                  curve.PoolTypeBase,
		CurvePlainOracle:           curve.PoolTypePlainOracle,
		CurveMeta:                  curve.PoolTypeMeta,
		CurveAave:                  curve.PoolTypeAave,
		CurveCompound:              curve.PoolTypeCompound,
		CurveTricrypto:             curve.PoolTypeTricrypto,
		CurveTwo:                   curve.PoolTypeTwo,
		Uni:                        uniswap.DexTypeUniswap,
		UniswapV3:                  uniswapv3.DexType,
		Biswap:                     biswap.DexTypeBiswap,
		Polydex:                    polydex.DexTypePolydex,
		Dmm:                        dmm.DexTypeDMM,
		Elastic:                    elastic.DexTypeElastic,
		Saddle:                     saddle.DexTypeSaddle,
		Nerve:                      nerve.DexTypeNerve,
		OneSwap:                    oneswap.DexTypeOneSwap,
		IronStable:                 ironstable.DexTypeIronStable,
		DodoClassical:              dodoclassical.PoolType,
		DodoVendingMachine:         dododvm.PoolType,
		DodoStablePool:             dododsp.PoolType,
		DodoPrivatePool:            dododpp.PoolType,
		DodoGasSavingPool:          dodogsp.PoolType,
		Velodrome:                  velodrome.DexType,
		VelodromeV2:                velodromev2.DexType,
		Velocimeter:                velocimeter.DexTypeVelocimeter,
		RamsesV2:                   uniswapv3.DexTypeRamsesV2,
		RangeV3Weighted:            rangev3weighted.DexType,
		PlatypusBase:               platypus.PoolTypePlatypusBase,
		PlatypusPure:               platypus.PoolTypePlatypusPure,
		PlatypusAvax:               platypus.PoolTypePlatypusAvax,
		WombatMain:                 wombat.PoolTypeWombatMain,
		WombatLsd:                  wombat.PoolTypeWombatLSD,
		GMX:                        gmx.DexTypeGmx,
		GMXGLP:                     gmxglp.DexTypeGmxGlp,
		MakerPSM:                   makerpsm.DexTypeMakerPSM,
		Synthetix:                  synthetix.DexTypeSynthetix,
		MadMex:                     madmex.DexTypeMadmex,
		Metavault:                  metavault.DexTypeMetavault,
		Lido:                       lido.DexTypeLido,
		LidoStEth:                  lidosteth.DexTypeLidoStETH,
		LimitOrder:                 limitorder.DexTypeLimitOrder,
		Fraxswap:                   fraxswap.DexTypeFraxswap,
		Camelot:                    camelot.DexTypeCamelot,
		MuteSwitch:                 muteswitch.DexTypeMuteSwitch,
		SyncSwapClassic:            syncswap.PoolTypeSyncSwapClassic,
		SyncSwapStable:             syncswap.PoolTypeSyncSwapStable,
		SyncSwapV2Classic:          syncswapv2classic.PoolTypeSyncSwapV2Classic,
		SyncSwapV2Stable:           syncswapv2stable.PoolTypeSyncSwapV2Stable,
		SyncSwapV2Aqua:             syncswapv2aqua.PoolTypeSyncSwapV2Aqua,
		PancakeV3:                  uniswapv3.DexTypePancakeV3,
		PancakeInfinityCL:          pancakeinfinitycl.DexType,
		PancakeInfinityBin:         pancakeinfinitybin.DexType,
		PancakeStable:              pancakestable.DexType,
		LiquidFiProp:               liquidfiprop.DexType,
		MaverickV1:                 maverickv1.DexTypeMaverickV1,
		AlgebraV1:                  algebrav1.DexTypeAlgebraV1,
		IZiSwap:                    iziswap.DexTypeiZiSwap,
		WCM:                        wcm.DexType,
		WooFiV2:                    woofiv2.DexTypeWooFiV2,
		WooFiV21:                   woofiv21.DexTypeWooFiV21,
		Equalizer:                  equalizer.DexTypeEqualizer,
		SwapBasedPerp:              swapbasedperp.DexTypeSwapBasedPerp,
		USDFi:                      usdfi.DexTypeUSDFi,
		MantisSwap:                 mantisswap.DexTypeMantisSwap,
		Vooi:                       vooi.DexTypeVooi,
		PolMatic:                   polmatic.DexTypePolMatic,
		KokonutCrypto:              kokonutcrypto.DexTypeKokonutCrypto,
		LiquidityBookV21:           liquiditybookv21.DexTypeLiquidityBookV21,
		LiquidityBookV20:           liquiditybookv20.DexTypeLiquidityBookV20,
		Smardex:                    smardex.DexTypeSmardex,
		IlyrisLB:                   ilyrislb.DexType,
		Integral:                   integral.DexTypeIntegral,
		Fxdx:                       fxdx.DexTypeFxdx,
		UniPool:                    unipool.DexType,
		UniPoolV3:                  unipoolv3.DexType,
		UniswapV1:                  uniswapv1.DexType,
		UniswapV2:                  uniswapv2.DexType,
		QuickPerps:                 quickperps.DexTypeQuickperps,
		BalancerV1:                 balancerv1.DexType,
		BalancerV2ComposableStable: balancerv2composablestable.DexType,
		BalancerV2Stable:           balancerv2stable.DexType,
		BalancerV2Weighted:         balancerv2weighted.DexType,
		BalancerV3ECLP:             balancerv3eclp.DexType,
		BalancerV3QuantAMM:         balancerv3quantamm.DexType,
		BalancerV3Stable:           balancerv3stable.DexType,
		BalancerV3Weighted:         balancerv3weighted.DexType,
		VelocoreV2CPMM:             velocorev2cpmm.DexType,
		VelocoreV2WombatStable:     velocorev2wombatstable.DexType,
		Fulcrom:                    fulcrom.DexTypeFulcrom,
		SolidlyV2:                  solidlyv2.DexType,
		SolidlyV3:                  uniswapv3.DexTypeSolidlyV3,
		Gyroscope2CLP:              gyro2clp.DexType,
		Gyroscope3CLP:              gyro3clp.DexType,
		GyroscopeECLP:              gyroeclp.DexType,
		ZkEraFinance:               zkerafinance.DexType,
		EtherfiEETH:                eeth.DexType,
		EtherfiWEETH:               weeth.DexType,
		BancorV21:                  bancorv21.DexType,
		BancorV3:                   bancorv3.DexType,
		CurveStablePlain:           plain.DexType,
		CurveStableNg:              curvestableng.DexType,
		CurveStableMetaNg:          curvestablemetang.DexType,
		CurveTriCryptoNg:           curvetricryptong.DexType,
		CurveTwoCryptoNg:           curvetwocryptong.DexType,
		CurveLlamma:                curvellamma.DexType,
		CurveLending:               curvelending.DexType,
		KelpRSETH:                  rseth.DexType,
		KelpRSETHL2:                rsethl2.DexType,
		RocketPoolRETH:             reth.DexType,
		SwellSWETH:                 sweth.DexType,
		SwellRSWETH:                rsweth.DexType,
		BedrockUniETH:              unieth.DexType,
		BedrockUniBTC:              unibtc.DexType,
		PufferPufETH:               pufeth.DexType,
		EthenaSusde:                susde.DexType,
		MakerSavingsDai:            savingsdai.DexType,
		NomiSwapStable:             nomiswap.DexType,
		NativeV3:                   nativev3.DexType,
		RenzoEZETH:                 ezeth.DexType,
		Slipstream:                 uniswapv3.DexTypeSlipstream,
		NuriV2:                     uniswapv3.DexTypeNuriV2,
		EtherVista:                 ethervista.DexType,
		MkrSky:                     mkrsky.DexType,
		DaiUsds:                    daiusds.DexType,
		SaturnUsdat:                saturnusdat.DexType,
		UsdAi:                      usd_ai.DexType,
		Ambient:                    ambient.DexType,
		MaverickV2:                 maverickv2.DexType,
		LitePSM:                    litepsm.DexTypeLitePSM,
		Usd0PP:                     usd0pp.DexType,
		UpshiftUsdf:                upshiftusdf.DexType,
		UpshiftVaultV2:             upshiftvaultv2.DexType,
		GenericSimpleRate:          genericsimplerate.DexType,
		ListaStake:                 listastake.DexType,
		RingSwap:                   ringswap.DexType,
		PrimeETH:                   primeeth.DexType,
		CaliberProp:                caliberprop.DexType,
		StaderETHx:                 staderethx.DexType,
		Feltir:                     feltir.DexType,
		Flap:                       flap.DexType,
		FlowstateC1:                flowstatec1.DexType,
		FluidVaultT1:               fluidVaultT1.DexType,
		FluidDexT1:                 fluidDexT1.DexType,
		FluidDexLite:               fluidDexLite.DexType,
		CmETH:                      cmeth.DexType,
		MantleETH:                  meth.DexType,
		OndoUSDY:                   ondousdy.DexType,
		Baseline:                   baseline.DexType,
		Clear:                      clear.DexType,
		ClearV2:                    clearv2.DexType,
		Clipper:                    clipper.DexType,
		DeltaSwapV1:                deltaswapv1.DexType,
		Ammalgam:                   ammalgam.DexType,
		SfrxETH:                    sfrxeth.DexType,
		SfrxETHConvertor:           sfrxethconvertor.DexType,
		EtherfiVampire:             etherfivampire.DexType,
		AlgebraIntegral:            algebraintegral.DexType,
		LO1inch:                    lo1inch.DexType,
		VirtualFun:                 virtualfun.DexType,
		VirtualFunV2:               virtualfunv2.DexType,
		BeetsSS:                    beetsss.DexType,
		SwapXV2:                    swapxv2.DexType,
		EtherFieBTC:                etherfiebtc.DexType,
		UniswapV4:                  uniswapv4.DexType,
		OvernightUsdp:              overnightusdp.DexType,
		SkyPSM:                     skypsm.DexType,
		Honey:                      honey.DexType,
		PandaFun:                   pandafun.DexType,
		PonsV2:                     ponsv2.DexType,
		Ekubo:                      ekubo.DexType,
		EkuboV3:                    ekubov3.DexType,
		ERC4626:                    erc4626.DexType,
		ERC7575:                    erc7575.DexType,
		HiddenOcean:                hiddenocean.DexType,
		HyETH:                      hyeth.DexType,
		HyperAMM:                   hyperamm.DexType,
		Ghost:                      ghost.DexType,
		MimSwap:                    mimswap.DexType,
		Monolith:                   monolith.DexType,
		Mooniswap:                  mooniswap.DexType,
		InfinityPools:              infinitypools.DexType,
		Brownfi:                    brownfi.DexType,
		KyberPMM:                   valueobject.ExchangeKyberPMM,
		Pmm1:                       valueobject.ExchangePmm1,
		Pmm2:                       valueobject.ExchangePmm2,
		Pmm3:                       valueobject.ExchangePmm3,
		SwaapV2:                    valueobject.ExchangeSwaapV2,
		Bebop:                      valueobject.ExchangeBebop,
		HashflowV3:                 valueobject.ExchangeHashflowV3,
		Dexalot:                    valueobject.ExchangeDexalot,
		UniswapLO:                  uniswaplo.DexType,
		EulerSwap:                  eulerswapv1.DexType,
		EulerSwapV2:                eulerswapv2.DexType,
		AaveV3:                     aavev3.DexType,
		CompoundV2:                 compoundv2.DexType,
		CompoundV3:                 compoundv3.DexType,
		AngleTransmuter:            angletransmuter.DexType,
		Synthereum:                 synthereum.DexType,
		GenericArm:                 genericarm.DexType,
		GOHM:                       gohm.DexType,
		ArcadeFun:                  arcadecurve.DexType,
		ArenaBC:                    arenabc.DexType,
		XsolvBTC:                   xsolvbtc.DexType,
		Mento:                      mento.DexType,
		Midas:                      midas.DexType,
		MiroMigrator:               miromigrator.DexType,
		ArberaDen:                  arberaden.DexType,
		CUSD:                       cusd.DexType,
		ArberaZap:                  arberazap.DexType,
		MapleSyrup:                 maplesyrup.DexType,
		Gsm4626:                    gsm4626.DexType,
		NadFun:                     nadfun.DexType,
		NadSwap:                    nadswap.DexType,
		CloberOB:                   cloberob.DexType,
		CrystalOB:                  crystalob.DexType,
		NativeOB:                   nativeob.DexType,
		FluidDexV2:                 dexv2.DexType,
		Wildcard:                   wildcard.DexType,
		ValantisStex:               valantisstex.DexType,
		Infinifi:                   infinifi.DexType,
		Nabla:                      nabla.DexType,
		Tessera:                    tessera.DexType,
		ThogProp:                   thogprop.DexType,
		NemoProp:                   nemoprop.DexType,
		TideFiProp:                 tidefiprop.DexType,
		UmbraeDamm:                 umbraedamm.DexType,
		UmbraeDlmm:                 umbraedlmm.DexType,
		LiquidCore:                 liquidcore.DexType,
		USCoreProp:                 uscoreprop.DexType,
		SpireHyperCoreProp:         spirehypercoreprop.DexType,
		LiquidityParty:             liquidityparty.DexType,
		LunarBase:                  lunarbase.DexType,
		FrxUSD:                     frxusd.DexType,
		Elfomofi:                   elfomofi.DexType,
		EtherfiLiquid:              liquid.DexType,
		Smoothy:                    smoothy.DexType,
		Carbon:                     carbon.DexType,
		MetricPropAMM:              metricpropamm.DexType,
		KipseliProp:                kipseliprop.DexType,
		SomeswapV1:                 someswapv1.DexType,
		SomeswapV2:                 someswapv2.DexType,
		SpireProp:                  spireprop.DexType,
		WasabiProp:                 wasabiprop.DexType,
		Whlp:                       whlp.DexType,
		Obric:                      obric.DexType,
		Printr:                     printr.DexType,
		PrmFun:                     prmfun.DexType,
		Poe:                        poe.DexType,
		Canonic:                    canonic.DexType,
		Fermi:                      valueobject.ExchangeFermi,
		CapricornPamm:              capricornpamm.DexType,
		BounceTech:                 bouncetech.DexType,
		AltFun:                     altfun.DexType,
		FlywheelFun:                flywheelfun.DexType,
		ForteAMM:                   forteamm.DexType,
		DollarStore:                dollarstore.DexType,
		FxSave:                     fxsave.DexType,
		Prop1010:                   prop1010.DexType,
		OneInchAqua:                oneinchaqua.DexType,
		DopplerAMM:                 doppleramm.DexType,
		BiconomyProp:               biconomyprop.DexType,
		DaikonProp:                 daikonprop.DexType,
		EfraProp:                   efraprop.DexType,
		SyntropiaProp:              syntropiaprop.DexType,
		RhammProp:                  rhammprop.DexType,
		BoltProp:                   boltprop.DexType,
		FermiProp:                  valueobject.ExchangeFermiProp,
		Machima:                    machima.DexType,
		MetronomeSwap:              metronomeswap.DexType,
		FluxProp:                   valueobject.ExchangeFluxProp,
		ParityProp:                 parityprop.DexType,
		StonkbrokersFunV2:          stonkbrokersfunv2.DexType,
		Lunya:                      lunya.DexType,
		LunyaFun:                   lunyafun.DexType,
		SlyngFun:                   slyngfun.DexType,
		DeepstateOb:                deepstateob.DexType,
		NetStaking:                 netstaking.DexType,
		Gblin:                      gblin.DexType,
		EverlongFlamm:              everlongflamm.DexType,
		EfficientProp:              efficientprop.DexType,
		BTRProp:                    btrprop.DexType,
		KuruOB:                     kuruob.DexType,
		KuruOBV2:                   kuruobv2.DexType,
		NightlyProp:                nightlyprop.DexType,
		QuartzBackstop:             quartzbackstop.DexType,
		EtherfiRedemption:          etherfiredemption.DexType,
		OortProp:                   oortprop.DexType,
	}
)
