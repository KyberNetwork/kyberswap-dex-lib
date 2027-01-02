package valueobject

import "strings"

type Exchange string

const (
	Exchange1010Prop                    = "1010-prop"
	ExchangeAeonV2                      = "aeon-v2"
	ExchangeAeroCL                      = "aero-cl"
	ExchangeAeroV2Stable                = "aero-v2-stable"
	ExchangeAeroV2Volatile              = "aero-v2-volatile"
	ExchangeAlienBaseStableSwap         = "alien-base-stableswap"
	ExchangeAltFun                      = "alt-fun"
	ExchangeCalamari                    = "calamari"
	ExchangeFlywheelFun                 = "flywheel-fun"
	ExchangeAmbient                     = "ambient"
	ExchangeAmmalgamDLEX                = "ammalgam-dlex"
	ExchangeApeSwap                     = "apeswap"
	ExchangeArberaDen                   = "arbera-den"
	ExchangeArberaDenAmm                = "arbera-den-amm"
	ExchangeArberaStake                 = "arbera-stake"
	ExchangeArberaZap                   = "arbera-zap"
	ExchangeArbiDex                     = "arbi-dex"
	ExchangeArcadeFun                   = "arcade-fun"
	ExchangeArenaBC                     = "arena-bc"
	ExchangeAstroSwap                   = "astroswap"
	ExchangeAxial                       = "axial"
	ExchangeInkySwap                    = "inkyswap"
	ExchangeInkySwapV3                  = "inkyswap-v3"
	ExchangeMetricPropAMM               = "metric-propamm"
	ExchangeBabyDogeSwap                = "babydogeswap"
	ExchangeBakerySwap                  = "bakeryswap"
	ExchangeBalancerV1                  = "balancer-v1"
	ExchangeBalancerV2ComposableStable  = "balancer-v2-composable-stable"
	ExchangeBalancerV2Stable            = "balancer-v2-stable"
	ExchangeBalancerV2Weighted          = "balancer-v2-weighted"
	ExchangeBalancerV3ECLP              = "balancer-v3-eclp"
	ExchangeBalancerV3QuantAMM          = "balancer-v3-quantamm"
	ExchangeBalancerV3ReCLAMM           = "balancer-v3-reclamm"
	ExchangeBalancerV3Stable            = "balancer-v3-stable"
	ExchangeBalancerV3Weighted          = "balancer-v3-weighted"
	ExchangeBancorV3                    = "bancor-v3"
	ExchangeBancorV21                   = "bancor-v21"
	ExchangeBebop                       = "bebop"
	ExchangeBedrockUniBTC               = "bedrock-unibtc"
	ExchangeBedrockUniETH               = "bedrock-unieth"
	ExchangeBeefySonic                  = "beefy-sonic"
	ExchangeBeethovenXComposableStable  = "beethovenx-composable-stable"
	ExchangeBeethovenXStable            = "beethovenx-stable"
	ExchangeBeethovenXV3ECLP            = "beethovenx-v3-eclp"
	ExchangeBeethovenXV3QuantAMM        = "beethovenx-v3-quantamm"
	ExchangeBeethovenXV3ReCLAMM         = "beethovenx-v3-reclamm"
	ExchangeBeethovenXV3Stable          = "beethovenx-v3-stable"
	ExchangeBeethovenXV3Weighted        = "beethovenx-v3-weighted"
	ExchangeBeethovenXWeighted          = "beethovenx-weighted"
	ExchangeBiconomyProp                = "biconomy-prop"
	ExchangeDaikonProp                  = "daikon-prop"
	ExchangeDopplerAMM                  = "doppler-amm"
	ExchangeDopplerFun                  = "doppler-fun"
	ExchangeForteAMM                    = "forte-amm"
	ExchangeDollarStore                 = "dollarstore"
	ExchangeBeetsSS                     = "beets-ss"
	ExchangeBeracaine                   = "beracaine"
	ExchangeBeraSwapComposableStable    = "beraswap-composable-stable"
	ExchangeBeraSwapStable              = "beraswap-stable"
	ExchangeBeraSwapWeighted            = "beraswap-weighted"
	ExchangeBiSwap                      = "biswap"
	ExchangeBMX                         = "bmx"
	ExchangeBMXGLP                      = "bmx-glp"
	ExchangeBounceTech                  = "bounce-tech"
	ExchangeBrownfi                     = "brownfi"
	ExchangeBrownfiV2                   = "brownfi-v2"
	ExchangeBrownfiV3                   = "brownfi-v3"
	ExchangeBurrBearComposableStable    = "burrbear-composable-stable"
	ExchangeBurrBearStable              = "burrbear-stable"
	ExchangeBurrBearWeighted            = "burrbear-weighted"
	ExchangeBushV3ReCLAMM               = "bush-v3-reclamm"
	ExchangeBushV3Stable                = "bush-v3-stable"
	ExchangeBushV3Weighted              = "bush-v3-weighted"
	ExchangeCaliberProp                 = "caliber-prop"
	ExchangeCanonic                     = "canonic"
	ExchangeCapricornPamm               = "capricorn-pamm"
	ExchangeCarbon                      = "carbon"
	ExchangeClear                       = "clear"
	ExchangeClearRFQ                    = "clear-rfq"
	ExchangeClearV2                     = "clear-v2"
	ExchangeClipper                     = "clipper"
	ExchangeCloberOB                    = "clober-ob"
	ExchangeCoinhaneV3ECLP              = "coinhane-v3-eclp"
	ExchangeCoinhaneV3ReCLAMM           = "coinhane-v3-reclamm"
	ExchangeCoinhaneV3Stable            = "coinhane-v3-stable"
	ExchangeCoinhaneV3Weighted          = "coinhane-v3-weighted"
	ExchangeCometh                      = "cometh"
	ExchangeCompoundV2                  = "compound-v2"
	ExchangeCronaSwap                   = "cronaswap"
	ExchangeCrystalOB                   = "crystal-ob"
	ExchangeCrystalOBV2                 = "crystal-ob-v2"
	ExchangeCurve                       = "curve"
	ExchangeCurveLending                = "curve-lending"
	ExchangeCurveLlamma                 = "curve-llamma"
	ExchangeCurveStableMetaNg           = "curve-stable-meta-ng"
	ExchangeCurveStableNg               = "curve-stable-ng"
	ExchangeCurveStablePlain            = "curve-stable-plain"
	ExchangeCurveTriCryptoNg            = "curve-tricrypto-ng"
	ExchangeCurveTwoCryptoNg            = "curve-twocrypto-ng"
	ExchangeCUSD                        = "cusd"
	ExchangeDaiUsds                     = "dai-usds"
	ExchangeDeepstateOb                 = "deepstate-ob"
	ExchangeDeltaSwapV1                 = "deltaswap-v1"
	ExchangeDexalot                     = "dexalot"
	ExchangeDinoSwap                    = "dinoswap"
	ExchangeDodo                        = "dodo"
	ExchangeDodoClassical               = "dodo-classical"
	ExchangeDodoPrivatePool             = "dodo-dpp"
	ExchangeDodoStablePool              = "dodo-dsp"
	ExchangeDodoGasSavingPool           = "dodo-gsp"
	ExchangeDodoVendingMachine          = "dodo-dvm"
	ExchangeDystopia                    = "dystopia"
	ExchangeEkubo                       = "ekubo"
	ExchangeEkuboV3                     = "ekubo-v3"
	ExchangeElfomofi                    = "elfomofi"
	ExchangeEllipsis                    = "ellipsis"
	ExchangeERC4626                     = "erc4626"
	ExchangeERC7575                     = "erc7575"
	ExchangeEthenaSusde                 = "ethena-susde"
	ExchangeEtherexV2                   = "etherex-v2"
	ExchangeEtherFieBTC                 = "etherfi-ebtc"
	ExchangeEtherfiEETH                 = "etherfi-eeth"
	ExchangeEtherfiRedemption           = "etherfi-redemption"
	ExchangeEtherfiLiquid               = "etherfi-liquid"
	ExchangeEfraProp                    = "efra-prop"
	ExchangeRhammProp                   = "rhamm-prop"
	ExchangeBoltProp                    = "bolt-prop"
	ExchangeEtherfiVampire              = "etherfi-vampire"
	ExchangeEtherfiWEETH                = "etherfi-weeth"
	ExchangeEtherVista                  = "ether-vista"
	ExchangeEulerSwap                   = "euler-swap"
	ExchangeEulerSwapV2                 = "euler-swap-v2"
	ExchangeEverlongFlamm               = "everlong-flamm"
	ExchangeEfficientProp               = "efficient-prop"
	ExchangeFakePool                    = "fake-pool"
	ExchangeFeltir                      = "feltir"
	ExchangeFermi                       = "fermi"
	ExchangeFermiProp                   = "fermi-prop"
	ExchangeFlap                        = "flap"
	ExchangeFlowstateC1                 = "flowstate-c1"
	ExchangeFxSave                      = "fxsave"
	ExchangeFluidDexLite                = "fluid-dex-lite"
	ExchangeFluidDexT1                  = "fluid-dex-t1"
	ExchangeFluidDexV2                  = "fluid-dex-v2"
	ExchangeFluidVaultT1                = "fluid-vault-t1"
	ExchangeFluidATokenSwap             = "fluid-atoken-swap"
	ExchangeFluxProp                    = "flux-prop"
	ExchangeFrontierECLP                = "frontier-eclp"
	ExchangeFrontierStable              = "frontier-stable"
	ExchangeFrontierWeighted            = "frontier-weighted"
	ExchangeFrxETH                      = "frxeth"
	ExchangeFrxUSD                      = "frxusd"
	ExchangeGblin                       = "gblin"
	ExchangeGenericArm                  = "generic-arm"
	ExchangeGeniusFun                   = "genius-fun"
	ExchangeGigaV2                      = "giga-v2"
	ExchangeGOHM                        = "gohm"
	ExchangeGravity                     = "gravity"
	ExchangeGsm4626                     = "gsm-4626"
	ExchangeGyroscope2CLP               = "gyroscope-2clp"
	ExchangeGyroscope3CLP               = "gyroscope-3clp"
	ExchangeGyroscopeECLP               = "gyroscope-eclp"
	ExchangeHanji                       = "hanji"
	ExchangeHashflowV3                  = "hashflow-v3"
	ExchangeHiddenOcean                 = "hidden-ocean"
	ExchangeHoney                       = "honey"
	ExchangeHyeth                       = "hyeth"
	ExchangeHyperAMM                    = "hyperamm"
	ExchangeHyperpieV2                  = "hyperpie-v2"
	ExchangeGhost                       = "ghost"
	ExchangeInfinifi                    = "infinifi-gateway"
	ExchangeInfinityPools               = "infinitypools"
	ExchangeIlyrisLB                    = "ilyris-lb"
	ExchangeIntegral                    = "integral"
	ExchangeJetSwap                     = "jetswap"
	ExchangeKanseiV2                    = "kansei-v2"
	ExchangeKatanaV3                    = "katana-v3"
	ExchangeKelpRSETH                   = "kelp-rseth"
	ExchangeKelpRSETHL2                 = "kelp-rseth-l2"
	ExchangeKodiakV2                    = "kodiak-v2"
	ExchangeKokonutCrypto               = "kokonut-crypto"
	ExchangeKrptoDex                    = "kryptodex"
	ExchangeKTX                         = "ktx"
	ExchangeKuruOB                      = "kuru-ob"
	ExchangeNativeOB                    = "native-ob"
	ExchangeKuruOBV2                    = "kuru-ob-v2"
	ExchangeKyberPMM                    = "kyber-pmm"
	ExchangeKipseliProp                 = "kipseli-prop"
	ExchangeKipseliPamm                 = "kipseli-pamm"
	ExchangeKaliberProp                 = "kaliber-prop"
	ExchangeKaliberRwaProp              = "kaliber-rwa-prop"
	ExchangeKyberSwapLimitOrder         = "kyberswap-limit-order"
	ExchangeKyberSwapLimitOrderDS       = "kyberswap-limit-order-v2"
	ExchangeLiquidCore                  = "liquidcore"
	ExchangeTsunamiV3                   = "tsunami-v3"
	ExchangeTydro                       = "tydro"
	ExchangeUSCoreProp                  = "uscore-prop"
	ExchangeSpireHyperCoreProp          = "spire-hypercore-prop"
	ExchangeLiquidityParty              = "liquidity-party"
	ExchangeIguanaDexStable             = "iguanadex-stable"
	ExchangeListaStable                 = "lista-stable"
	ExchangeListaStake                  = "lista-stake"
	ExchangeLitePSM                     = "lite-psm"
	ExchangeLO1inch                     = "lo1inch"
	ExchangeLoopLiquid                  = "loop-liquid"
	ExchangeLunarBase                   = "lunarbase"
	ExchangeLunya                       = "lunya"
	ExchangeLunyaFun                    = "lunya-fun"
	ExchangeMakerLido                   = "lido"
	ExchangeMakerLidoStETH              = "lido-steth"
	ExchangeMachima                     = "machima"
	ExchangeMakerPSM                    = "maker-psm"
	ExchangeMakerSavingsDai             = "maker-savingsdai"
	ExchangeMantaProp                   = "manta-prop"
	ExchangeMantisSwap                  = "mantisswap"
	ExchangeCmETH                       = "cmeth"
	ExchangeMantleETH                   = "meth"
	ExchangeMapleSyrup                  = "maple-syrup"
	ExchangeMaverickV2                  = "maverick-v2"
	ExchangeMemeBox                     = "memebox"
	ExchangeMento                       = "mento"
	ExchangeMeshSwap                    = "meshswap"
	ExchangeMetronomeSwap               = "metronome-swap"
	ExchangeMetropolis                  = "metropolis"
	ExchangeMidas                       = "midas"
	ExchangeMimSwap                     = "mimswap"
	ExchangeMiroMigrator                = "miro-migrator"
	ExchangeMkrSky                      = "mkr-sky"
	ExchangeMMF                         = "mmf"
	ExchangeMonolith                    = "monolith"
	ExchangeMooniswap                   = "mooniswap"
	ExchangeMorpheus                    = "morpheus"
	ExchangeMuteSwitch                  = "muteswitch"
	ExchangeNabla                       = "nabla"
	ExchangeNadFun                      = "nad-fun"
	ExchangeNadSwap                     = "nadswap"
	ExchangeNemoProp                    = "nemo-prop"
	ExchangeNativeV1                    = "native-v1"
	ExchangeNativeV2                    = "native-v2"
	ExchangeNativeV3                    = "native-v3"
	ExchangeNetStaking                  = "net-staking"
	ExchangeNightlyProp                 = "nightly-prop"
	ExchangeNomiswap                    = "nomiswap"
	ExchangeObric                       = "obric"
	ExchangeOETH                        = "oeth"
	ExchangeOmniBin                     = "omni-bin"
	ExchangeOmniCL                      = "omni-cl"
	ExchangeOndoUSDY                    = "ondo-usdy"
	ExchangeOneInchAqua                 = "1inch-aqua"
	ExchangeOneSwap                     = "oneswap"
	ExchangeOortProp                    = "oort-prop"
	ExchangeOvernightUsdp               = "overnight-usdp"
	ExchangePancake                     = "pancake"
	ExchangePancakeInfinityBin          = "pancake-infinity-bin"
	ExchangePancakeInfinityBinBrevis    = "pancake-infinity-bin-brevis"
	ExchangePancakeInfinityBinFairflow  = "pancake-infinity-bin-fairflow"
	ExchangePancakeInfinityCL           = "pancake-infinity-cl"
	ExchangePancakeInfinityCLAlpha      = "pancake-infinity-cl-alpha"
	ExchangePancakeInfinityCLBrevis     = "pancake-infinity-cl-brevis"
	ExchangePancakeInfinityCLDynamic    = "pancake-infinity-cl-dynamic"
	ExchangePancakeInfinityCLDualYield  = "pancake-infinity-cl-dualyield"
	ExchangePancakeInfinityCLFairflow   = "pancake-infinity-cl-fairflow"
	ExchangePancakeInfinityCLFeeManager = "pancake-infinity-cl-feemanager"
	ExchangePancakeInfinityCLGeniusMeme = "pancake-infinity-cl-geniusmeme"
	ExchangePancakeInfinityCLLO         = "pancake-infinity-cl-lo"
	ExchangePancakeInfinityCLStable     = "pancake-infinity-cl-stable"
	ExchangePancakeInfinityCLTax        = "pancake-infinity-cl-tax"
	ExchangePancakeLegacy               = "pancake-legacy"
	ExchangeLiquidFiProp                = "liquidfi-prop"
	ExchangePancakeStable               = "pancake-stable"
	ExchangePandaFun                    = "panda-fun"
	ExchangePantherSwap                 = "pantherswap"
	ExchangeParallelParallelizer        = "parallel-parallelizer"
	ExchangeParityProp                  = "parity-prop"
	ExchangePharaoh2                    = "pharaoh-2"
	ExchangePlatypus                    = "platypus"
	ExchangePmm1                        = "pmm-1"
	ExchangePmm2                        = "pmm-2"
	ExchangePmm3                        = "pmm-3"
	ExchangePmm4                        = "pmm-4"
	ExchangePmm5                        = "pmm-5"
	ExchangePmm6                        = "pmm-6"
	ExchangePmm7                        = "pmm-7"
	ExchangePmm8                        = "pmm-8"
	ExchangePmm9                        = "pmm-9"
	ExchangePmm10                       = "pmm-10"
	ExchangePmm11                       = "pmm-11"
	ExchangePmm12                       = "pmm-12"
	ExchangePmm13                       = "pmm-13"
	ExchangePmm14                       = "pmm-14"
	ExchangePolMatic                    = "pol-matic"
	ExchangePolycat                     = "polycat"
	ExchangePolyDex                     = "polydex"
	ExchangePoe                         = "poe"
	ExchangePoolParty                   = "pool-party"
	ExchangePrimeETH                    = "primeeth"
	ExchangePrismProp                   = "prism-prop"
	ExchangePufferPufETH                = "puffer-pufeth"
	ExchangeQuartzBackstop              = "quartz-backstop"
	ExchangeRaExchange                  = "ra-exchange"
	ExchangeRaExchangeV2                = "ra-exchange-v2"
	ExchangeRamses                      = "ramses"
	ExchangeRangeV3Weighted             = "range-v3-weighted"
	ExchangeRenzoEZETH                  = "renzo-ezeth"
	ExchangeRingSwap                    = "ringswap"
	ExchangeRocketPoolRETH              = "rocketpool-reth"
	ExchangeSafeSwap                    = "safeswap"
	ExchangeSavingsUSDS                 = "savings-usds"
	ExchangeSaturnUsdat                 = "saturn-usdat"
	ExchangeSboom                       = "sboom"
	ExchangeSfrxETH                     = "sfrxeth"
	ExchangeSfrxETHConvertor            = "sfrxeth-convertor"
	ExchangeShadowLegacy                = "shadow-legacy"
	ExchangeSkyPSM                      = "sky-psm"
	ExchangeSmardex                     = "smardex"
	ExchangeSmoothy                     = "smoothy"
	ExchangeSolidlyV2                   = "solidly-v2"
	ExchangeSomeSwapV1                  = "someswap-v1"
	ExchangeSomeSwapV2                  = "someswap-v2"
	ExchangeSonicMarket                 = "sonic-market"
	ExchangeSPendle                     = "spendle"
	ExchangeSlyngFun                    = "slyng-fun"
	ExchangeSpireProp                   = "spire-prop"
	ExchangeSpookySwap                  = "spookyswap"
	ExchangeSquadSwapBin                = "squadswap-bin"
	ExchangeSquadSwapCL                 = "squadswap-cl"
	ExchangeStaderETHx                  = "staderethx"
	ExchangeStonkbrokersFunV2           = "stonkbrokers-fun-v2"
	ExchangeSuperlendV3                 = "superlend-v3"
	ExchangeSushiSwap                   = "sushiswap"
	ExchangeSwaapV2                     = "swaap-v2"
	ExchangeSwapr                       = "swapr"
	ExchangeSwellRSWETH                 = "swell-rsweth"
	ExchangeSwellSWETH                  = "swell-sweth"
	ExchangeSwyrlV2                     = "swyrl-v2"
	ExchangeSyncSwap                    = "syncswap"
	ExchangeSyncSwapV2Aqua              = "syncswapv2-aqua"
	ExchangeSyncSwapV2Classic           = "syncswapv2-classic"
	ExchangeSyncSwapV2Stable            = "syncswapv2-stable"
	ExchangeSynthereum                  = "synthereum"
	ExchangeSynthetix                   = "synthetix"
	ExchangeSyntropiaProp               = "syntropia-prop"
	ExchangeTessera                     = "tessera"
	ExchangeThenaFusionV3               = "thena-fusion-v3"
	ExchangeThogProp                    = "thog-prop"
	ExchangeTideFiProp                  = "tidefi-prop"
	ExchangeUmbraeDamm                  = "umbrae-damm"
	ExchangeUmbraeDlmm                  = "umbrae-dlmm"
	ExchangeUniPool                     = "unipool"
	ExchangeUniPoolV3                   = "unipool-v3"
	ExchangeUniSwap                     = "uniswap"
	ExchangeUniswapLO                   = "uniswap-lo"
	ExchangeUniSwapV1                   = "uniswap-v1"
	ExchangeUniSwapV3                   = "uniswapv3"
	ExchangeSoneVibeV3                  = "sonevibe-v3"
	ExchangeUniswapV4                   = "uniswap-v4"
	ExchangeUniswapV4Aegis              = "uniswap-v4-aegis"
	ExchangeUniswapV4AegisProp          = "uniswap-v4-aegisprop"
	ExchangeUniswapV4Alpha              = "uniswap-v4-alpha"
	ExchangeUniswapV4Alphix             = "uniswap-v4-alphix"
	ExchangeUniswapV4Angstrom           = "uniswap-v4-angstrom"
	ExchangeUniswapV4AngstromL2         = "uniswap-v4-angstrom-l2"
	ExchangeUniswapV4ApeFun             = "uniswap-v4-apefun"
	ExchangeUniswapV4Arcade             = "uniswap-v4-arcade"
	ExchangeUniswapV4Arena              = "uniswap-v4-arena"
	ExchangeUniswapV4Arrakis            = "uniswap-v4-arrakis"
	ExchangeUniswapV4B20                = "uniswap-v4-b20"
	ExchangeUniswapV4BunniV2            = "uniswap-v4-bunni-v2"
	ExchangeUniswapV4Cashcat            = "uniswap-v4-cashcat"
	ExchangeUniswapV4Clanker            = "uniswap-v4-clanker"
	ExchangeUniswapV4CooCoo             = "uniswap-v4-coocoo"
	ExchangeUniswapV4Cult               = "uniswap-v4-cult"
	ExchangeUniswapV4DaosWorld          = "uniswap-v4-daosworld"
	ExchangeUniswapV4Deli               = "uniswap-v4-deli"
	ExchangeUniswapV4Doppler            = "uniswap-v4-doppler"
	ExchangeUniswapV4DualPool           = "uniswap-v4-dualpool"
	ExchangeUniswapV4Euler              = "uniswap-v4-euler"
	ExchangeUniswapV4EulerV2            = "uniswap-v4-euler-v2"
	ExchangeUniswapV4EVPLUSAI           = "uniswap-v4-evplusai"
	ExchangeUniswapV4FableCurve         = "uniswap-v4-fablecurve"
	ExchangeUniswapV4Fables             = "uniswap-v4-fables"
	ExchangeUniswapV4FairFlow           = "uniswap-v4-fairflow"
	ExchangeUniswapV4Flaunch            = "uniswap-v4-flaunch"
	ExchangeUniswapV4GlueHook           = "uniswap-v4-gluehook"
	ExchangeUniswapV4HyFiProp           = "uniswap-v4-hyfiprop"
	ExchangeUniswapV4Hermes             = "uniswap-v4-hermes"
	ExchangeUniswapV4Inverse            = "uniswap-v4-inverse"
	ExchangeUniswapV4Kalos              = "uniswap-v4-kalos"
	ExchangeUniswapV4Kem                = "uniswap-v4-kem"
	ExchangeUniswapV4Livo               = "uniswap-v4-livo"
	ExchangeUniswapV4LotFlow            = "uniswap-v4-lotflow"
	ExchangeUniswapV4Mofo               = "uniswap-v4-mofo"
	ExchangeUniswapV4Moonpot            = "uniswap-v4-moonpot"
	ExchangeUniswapV4NavJit             = "uniswap-v4-navjit"
	ExchangeUniswapV4NftStrategy        = "uniswap-v4-nftstrat"
	ExchangeUniswapV4O1                 = "uniswap-v4-o1"
	ExchangeUniswapV4OdysFun            = "uniswap-v4-odysfun"
	ExchangeUniswapV4OneToken           = "uniswap-v4-onetoken"
	ExchangeUniswapV4OzLimitOrder       = "uniswap-v4-lo"
	ExchangeUniswapV4PonsV2             = "uniswap-v4-pons-v2"
	ExchangeUniswapV4Poseidon           = "uniswap-v4-poseidon"
	ExchangeUniswapV4Prm                = "uniswap-v4-prm"
	ExchangeUniswapV4Reafund            = "uniswap-v4-reafund"
	ExchangeUniswapV4Renzo              = "uniswap-v4-renzo"
	ExchangeUniswapV4ST0x               = "uniswap-v4-st0x"
	ExchangeUniswapV4StableStable       = "uniswap-v4-stable-stable"
	ExchangeUniswapV4StablesFast        = "uniswap-v4-stables-fast"
	ExchangeUniswapV4TickerDualPool     = "uniswap-v4-ticker-dualpool"
	ExchangeUniswapV4TickerMeme         = "uniswap-v4-ticker-meme"
	ExchangeUniswapV4Volatile           = "uniswap-v4-volatile"
	ExchangeUniswapV4Zora               = "uniswap-v4-zora"
	ExchangeUpshiftUsdf                 = "upshift-usdf"
	ExchangeUpshiftVaultV2              = "upshift-vaultv2"
	ExchangeUsd0PP                      = "usd0pp"
	ExchangeUsdAi                       = "usd-ai"
	ExchangeUsdsLitePsm                 = "usds-lite-psm"
	ExchangeValantisStex                = "valantis-stex"
	ExchangeVelocoreV2CPMM              = "velocore-v2-cpmm"
	ExchangeVelocoreV2WombatStable      = "velocore-v2-wombat-stable"
	ExchangeVelodromeCL2                = "velodrome-cl-2"
	ExchangeVelodromeCL3                = "velodrome-cl-3"
	ExchangeVelodromeV2                 = "velodrome-v2"
	ExchangeVirtualFun                  = "virtual-fun"
	ExchangeVirtualFunV2                = "virtual-fun-v2"
	ExchangeVooi                        = "vooi"
	ExchangeWagyuSwap                   = "wagyuswap"
	ExchangeWasabiProp                  = "wasabi-prop"
	ExchangeWault                       = "wault"
	ExchangeWBETH                       = "wbeth"
	ExchangeWildcard                    = "wildcard"
	ExchangeWombat                      = "wombat"
	ExchangeWHLP                        = "whlp"
	ExchangeWooFiV2                     = "woofi-v2"
	ExchangeWCM                         = "wcm"
	ExchangeWooFiV3                     = "woofi-v3"
	ExchangeWrappedNative               = "wrapped-native"
	ExchangeWRSETH                      = "wrseth"
	ExchangeZkSwapStable                = "zkswap-stable"
	ExchangeCustomWrappedNative         = "custom-wrapped-native"
	ExchangeXSolvBTC                    = "xsolvbtc"
	ExchangePrintr                      = "printr"
	ExchangeBaseline                    = "baseline"
	ExchangeBTRProp                     = "btr-prop"
	ExchangeBopAMM                      = "bop-amm"
	ExchangePonsFun                     = "pons-fun"
	ExchangePonsV2                      = "pons-v2"
	ExchangePrmFun                      = "prm-fun"
	ExchangeTitanProp                   = "titan-prop"
	ExchangeOdysFun                     = "odys-fun"
	ExchangeStelaxisProp                = "stelaxis-prop"
)

var RFQSourceSet = map[Exchange]struct{}{
	ExchangeKyberSwapLimitOrderDS: {},
	ExchangeLO1inch:               {},

	ExchangeBebop:      {},
	ExchangeClearRFQ:   {},
	ExchangeClipper:    {},
	ExchangeDexalot:    {},
	ExchangeHashflowV3: {},
	ExchangeKyberPMM:   {},
	ExchangeNativeV1:   {},
	ExchangeNativeV2:   {},
	ExchangePmm1:       {},
	ExchangePmm2:       {},
	ExchangePmm3:       {},
	ExchangePmm4:       {},
	ExchangePmm5:       {},
	ExchangePmm6:       {},
	ExchangePmm7:       {},
	ExchangePmm8:       {},
	ExchangePmm9:       {},
	ExchangePmm10:      {},
	ExchangePmm11:      {},
	ExchangePmm12:      {},
	ExchangePmm13:      {},
	ExchangePmm14:      {},
	ExchangeSwaapV2:    {},
	ExchangeUniswapLO:  {},
}

// pmmSourcePrefix matches the "pmm-N" generic maker slot family, so a newly onboarded pmm-N
// is classified as an RFQ source purely by config (no dex-lib release needed for the next N).
const pmmSourcePrefix = "pmm-"

func IsRFQSource[T ~string](exchange T) bool {
	if _, ok := RFQSourceSet[Exchange(exchange)]; ok {
		return true
	}
	return strings.HasPrefix(string(exchange), pmmSourcePrefix)
}

// LimitOrderSourceSet is the set of passive limit-order exchanges. Their orders are signed ahead of
// time, unlike a maker quoting per request.
var LimitOrderSourceSet = map[Exchange]struct{}{
	ExchangeKyberSwapLimitOrder:   {},
	ExchangeKyberSwapLimitOrderDS: {},
	ExchangeLO1inch:               {},
	ExchangeUniswapLO:             {},
}

func IsLimitOrderSource[T ~string](exchange T) bool {
	_, ok := LimitOrderSourceSet[Exchange(exchange)]
	return ok
}

// needFallbackSourceSet is a set of exchanges that
// need to have a fallback swap (in addition to RFQ sources).
var needFallbackSourceSet = map[Exchange]struct{}{
	ExchangeMetricPropAMM: {},
	ExchangeWooFiV3:       {},
	ExchangeBrownfiV2:     {},
	ExchangeBrownfiV3:     {},
	ExchangeMento:         {},
	ExchangeEfficientProp: {}, // fills only in its block builder's blocks, reverts in another's
}

func NeedsFallbackSource[T ~string](exchange T) bool {
	if _, ok := needFallbackSourceSet[Exchange(exchange)]; ok {
		return true
	}

	return IsRFQSource(exchange)
}

// PropAMMSourceSet is ordered by integration time (oldest first).
var PropAMMSourceSet = map[Exchange]struct{}{
	ExchangeTessera:            {},
	ExchangeElfomofi:           {},
	ExchangeWildcard:           {},
	ExchangeKipseliProp:        {},
	ExchangeWasabiProp:         {},
	ExchangeObric:              {},
	ExchangePoe:                {},
	ExchangeFermi:              {},
	ExchangeCapricornPamm:      {},
	ExchangeKipseliPamm:        {},
	ExchangeBopAMM:             {},
	ExchangeCaliberProp:        {},
	ExchangeKaliberProp:        {},
	ExchangeKaliberRwaProp:     {},
	Exchange1010Prop:           {},
	ExchangeGhost:              {},
	ExchangeMetricPropAMM:      {},
	ExchangeFermiProp:          {},
	ExchangeUniswapV4AegisProp: {},
	ExchangeFluxProp:           {},
	ExchangeTitanProp:          {},
	ExchangeParityProp:         {},
	ExchangePrismProp:          {},
	ExchangeMantaProp:          {},
	ExchangeTideFiProp:         {},
	ExchangeThogProp:           {},
	ExchangeSpireProp:          {},
	ExchangeUSCoreProp:         {},
	ExchangeSpireHyperCoreProp: {},
	ExchangeNemoProp:           {},
	ExchangeBTRProp:            {},
	ExchangeUniswapV4HyFiProp:  {},
	ExchangeLiquidFiProp:       {},
	ExchangeBiconomyProp:       {},
	ExchangeDaikonProp:         {},
	ExchangeStelaxisProp:       {},
	ExchangeEfraProp:           {},
	ExchangeRhammProp:          {},
	ExchangeNightlyProp:        {},
	ExchangeSyntropiaProp:      {},
	ExchangeBoltProp:           {},
	ExchangeEfficientProp:      {},
	ExchangeOortProp:           {},
}

func IsPropAMMSource[T ~string](exchange T) bool {
	_, contained := PropAMMSourceSet[Exchange(exchange)]
	return contained
}

// SingleSwapSourceSet is a set of exchanges that
// only allow a single swap in a route.
var SingleSwapSourceSet = map[Exchange]struct{}{
	ExchangeBebop:            {},
	ExchangeBoltProp:         {},
	ExchangeEfficientProp:    {},
	ExchangeClipper:          {},
	ExchangeOvernightUsdp:    {},
	ExchangeEulerSwap:        {},
	ExchangeEulerSwapV2:      {},
	ExchangeUniswapV4Euler:   {},
	ExchangeUniswapV4EulerV2: {},
	ExchangeUniswapV4Hermes:  {},
	ExchangeWooFiV3:          {},
}

func IsSingleSwapSource[T ~string](exchange T) bool {
	_, ok := SingleSwapSourceSet[Exchange(exchange)]
	return ok
}

func HasLimitCheck[T ~string](exchange T) bool {
	switch Exchange(exchange) {
	case ExchangeKyberSwapLimitOrder, ExchangeKyberSwapLimitOrderDS:
		return false
	case ExchangeIntegral, ExchangeFluidDexT1, ExchangeMidas, ExchangeAltFun, ExchangeBounceTech:
		return true
	}
	return IsRFQSource(exchange)
}
