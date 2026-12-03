// Code generated from the deployed UniPoolPair and UniPoolFactory ABIs. DO NOT EDIT.

package tracker

// pairEvents is every event of the deployed pair's ABI (80), by name: its signature and topic0.
var pairEvents = [...]eventSig{
	{name: "AGammaRampStarted", signature: "AGammaRampStarted(uint64,uint64,uint64,uint64,uint64)", topic0: MustHash("0x1fd43618d000b3f3edbea6dcaddc27a9179f1eb8fb6057d74ef1f72c5bc52bbf")},
	{name: "AGammaRampStopped", signature: "AGammaRampStopped(uint64,uint64)", topic0: MustHash("0xd1666080a72bd24fe86dd64388b9a218a972aea34e5d78ba9ec2452978301e04")},
	{name: "AccrualSync", signature: "AccrualSync(uint256,uint256,uint256,uint256,uint256,uint256,uint256)", topic0: MustHash("0xd538b265432f6a45776f325884e81831d6923ddd58b8a2f3a1b76526c1ee1b9a")},
	{name: "BorrowLimitBpsUpdated", signature: "BorrowLimitBpsUpdated(uint16)", topic0: MustHash("0x4562ed7f8ca73a98165ad6fee33e340a8fa97fd9e3065b89a8ed4bb23d1524dd")},
	{name: "Burn", signature: "Burn(address,address,uint256,uint128,uint128,uint128,uint128,bool)", topic0: MustHash("0x22f20c64975975e5462d80343036d20f46e305adc6d8ff01fbe7308d500d5eea")},
	{name: "CapacityModelUpdated", signature: "CapacityModelUpdated(address)", topic0: MustHash("0x7441ce9ff6ae257ec772bc4c2e486a1a91f9cc91cd4b96c812a788c613327aa3")},
	{name: "ClosedSlotSettled", signature: "ClosedSlotSettled(uint256,bool,bool,uint64,uint256,uint256)", topic0: MustHash("0x01d61c8b447e7ca0028c21152c2c02b0858f65e15058017c8e1317808c97aa55")},
	{name: "CollateralLendToggled", signature: "CollateralLendToggled(uint256,bool,bool,uint128,uint128,uint128,uint128,uint128,uint128,uint256)", topic0: MustHash("0x3c5b6201f021a61e1d8422fe4e19e5b424a3a77f1bd69a24b529ab0758166552")},
	{name: "CurveCheckpointRefreshed", signature: "CurveCheckpointRefreshed(uint256,uint256,uint256,uint256)", topic0: MustHash("0x5916f81680850e1c4042657c62036886f6dd75ae9582283a3d9803e0c84e0604")},
	{name: "DebtSync", signature: "DebtSync(bool,uint128,uint256)", topic0: MustHash("0x0095a3af38a2339ec0f91a956f6f8ed6924dc2cde4e7e7c3af04aef2df244ddc")},
	{name: "DynamicFeeUpdated", signature: "DynamicFeeUpdated(uint24,uint64)", topic0: MustHash("0xb7fbe5a2b4859d434529147b7f70f27679f2e35e7e34aad48b1340519207a1e1")},
	{name: "EIP712DomainChanged", signature: "EIP712DomainChanged()", topic0: MustHash("0x0a6387c9ea3628b88a633bb4f3b151770f70085117a15f9bf3787cda53f13d31")},
	{name: "ExecBucketPotUpdated", signature: "ExecBucketPotUpdated(uint256,bool,uint256)", topic0: MustHash("0x858216cbc382e424c492c3b39a45dbfd27887bcc82930bb50ae28978f529702a")},
	{name: "ExecBucketRescaled", signature: "ExecBucketRescaled(uint256,(bool,bool,uint64,uint256,uint256,uint256,uint256,uint256,uint256))", topic0: MustHash("0xac7a3699988146912f9166691bdff07bcfeab5c1772b38d01f2379f38f9eae6f")},
	{name: "ExecBucketUpdated", signature: "ExecBucketUpdated(uint256,(bool,bool,uint256,uint256,uint256,uint256,uint256,uint256,uint256,uint256,uint256,uint256,uint256))", topic0: MustHash("0xcf6a1ff36466eb7a4ce22d64e790023a5cd60703a5270709c11daab06d7ce3ea")},
	{name: "FeeCollectorUpdated", signature: "FeeCollectorUpdated(address)", topic0: MustHash("0xe5693914d19c789bdee50a362998c0bc8d035a835f9871da5d51152f0582c34f")},
	{name: "FeeSync", signature: "FeeSync(uint128,uint128,uint128,uint128)", topic0: MustHash("0x9f95cc62108f0a49d97cb1f65c61bb9e406e5770ad20b600babb2a5172656e84")},
	{name: "FeesUpdated", signature: "FeesUpdated(uint24,uint24,uint24)", topic0: MustHash("0xa6e0fd86f061cb7f76e3dac3ba9ca74bd8da6e37f7dd77c3298b60c772c4a35c")},
	{name: "FillLedgersUpdated", signature: "FillLedgersUpdated(bool,uint128,uint128,uint256)", topic0: MustHash("0xde8cdba2da893964ccb4bc2140465be120428763cdc98062fcfb6d6250efe42f")},
	{name: "FillTicksUpdated", signature: "FillTicksUpdated(uint16,uint16)", topic0: MustHash("0x81e42689ca76f154a3c5d69c3dfaeee57d4ee6a257c54b9c671232f99ed017fa")},
	{name: "FlashLoan", signature: "FlashLoan(address,address,uint256,uint256)", topic0: MustHash("0x0d7d75e01ab95780d3cd1c8ec0dd6c2ce19e3a20427eec8bf53283b6fb8e95f0")},
	{name: "FlipCellUpdated", signature: "FlipCellUpdated(int24,uint128,uint128,uint128,uint64)", topic0: MustHash("0x7fd941fd332a5ab2107b77aaef158f24a07dcea0ffce6db607462683e82e38f4")},
	{name: "FrontingUnwound", signature: "FrontingUnwound(bool,uint128,int128,bool)", topic0: MustHash("0x7f5ad9010d9d91598bded290c3d7d2aa79c928941b84e8b12b833b2b149353c0")},
	{name: "Initialized", signature: "Initialized(uint64)", topic0: MustHash("0xc7f505b2f371ae2175ee4913f4499e1f2633a7b5936321eed1cdaeb6115181d2")},
	{name: "InterestRatesUpdated", signature: "InterestRatesUpdated(address,uint24,uint16,uint32,uint32,uint32)", topic0: MustHash("0x03a60265d82e730a251e4eb04a55d814f6fc15f84a609ec55f4345722af41d3b")},
	{name: "LPTokenSet", signature: "LPTokenSet(address)", topic0: MustHash("0xc905967aaba4b9e1a69c16183e43f35d63ca99daf679be5e45512688ebdbd86a")},
	{name: "LendBorrowBpsUpdated", signature: "LendBorrowBpsUpdated(uint16)", topic0: MustHash("0x8fab966788f55806a013464572c1468774a02bdd6e79654f0cff39cc9812f396")},
	{name: "LendFactorUpdated", signature: "LendFactorUpdated(bool,uint32)", topic0: MustHash("0xbd988eb863b021932853034715cf74639e4655e30f097114fcefd629ea57f830")},
	{name: "LentOrderFactorUpdated", signature: "LentOrderFactorUpdated(uint32)", topic0: MustHash("0x567e55784d37aa131b7ee47b025b496fa48d0bbe2aae363382147024cd9a50e8")},
	{name: "LiquidatedTick", signature: "LiquidatedTick(uint256,bool,uint256,uint128,uint128,uint128,uint128,uint256,uint128)", topic0: MustHash("0x8387e95489ab43aa5cd9a263a3f786386f79ce27a123e4cffce8615a61f33bec")},
	{name: "LiquidationCommitted", signature: "LiquidationCommitted(bool,(bool,uint256,uint256,uint128,uint128,uint128,uint128,uint128,uint128,uint256,uint128,uint256,uint128,uint128),uint128)", topic0: MustHash("0x5705b44fbd9e69b26ed020dd8195ebe6db8109019793345f03442e2836c943d1")},
	{name: "LiquidationPenaltyBpsUpdated", signature: "LiquidationPenaltyBpsUpdated(uint16)", topic0: MustHash("0xd599b73320046368adf17d7d3bb9d9e598ff5d8c558980ae91e3bf68e0330ea6")},
	{name: "LiquidityDeposited", signature: "LiquidityDeposited(address,int24,uint128,uint128,uint128,uint128,uint64,uint128,uint128,uint128)", topic0: MustHash("0x9ebc87034089ff77fb6762f82e2dd4ee9b6d444420098beaee21c64f930d93ad")},
	{name: "LiquidityLocked", signature: "LiquidityLocked(uint256)", topic0: MustHash("0x0b177c6d9c2aafdc1522f87e503e6d37d8a4692c1cf8c2530c187b0033bcfc94")},
	{name: "LiquidityRedeemed", signature: "LiquidityRedeemed(address,int24,uint128,uint128,uint128,uint128,uint128,uint128,uint128)", topic0: MustHash("0x099c13021039084534c8d92d1bacac5f2ecf1e98f6320c46b128425ff8b1997c")},
	{name: "LiquidityTransferred", signature: "LiquidityTransferred(address,address,int24,uint128,uint128,uint128,uint64)", topic0: MustHash("0xc8fb24ca917ee5e56185d867ba0318bf4e08ae273ec78dacc03494dc1f800a05")},
	{name: "Loan", signature: "Loan(address,address,uint256,(bool,uint256,uint128,uint128,bool,uint128,uint128,uint256,uint128))", topic0: MustHash("0x4cc7f6c42ec84b62c3057f7f9ed115f8aaa209b70cd7bdcd3adc058c5577c76a")},
	{name: "LoanFeeUpdated", signature: "LoanFeeUpdated(address,uint24)", topic0: MustHash("0x3e10a76d20731316ab9fc2ae7977ac6917e8a4ced6ac377f62efb1cb0819a81e")},
	{name: "LoanOwnershipTransferred", signature: "LoanOwnershipTransferred(uint256,address,address)", topic0: MustHash("0x04766290767cac0282bc7fade77e1abd133cc62fc003fa39f534a8c2cda5c14b")},
	{name: "LoanRepaid", signature: "LoanRepaid(address,uint256,address,(uint128,uint256,uint128,uint128,uint128,uint128,uint256,uint128,uint256,uint128))", topic0: MustHash("0x7b0ebf197e4f25b0def80cb37e49b9973bc2f2995282f47ef56ef5a71a069276")},
	{name: "LoanTickMoved", signature: "LoanTickMoved(address,uint256,address,(bool,uint256,uint256,uint128,uint128))", topic0: MustHash("0xe77b445d07825d0f3788917f7b407cbcac7d5e66a8b53a2a2b86c82978fb7f9b")},
	{name: "MakerFeesUpdated", signature: "MakerFeesUpdated(uint24,uint24)", topic0: MustHash("0x71f32fb6f0ce6668bdb132ef92875e591ec7f1bddd7aacf023af23a97799a0d8")},
	{name: "MaxBorrowPerTickAndRangeUpdated", signature: "MaxBorrowPerTickAndRangeUpdated(uint32,uint32)", topic0: MustHash("0x8bc9413adae9d69fefc33dcbfdbaa694552fd1778dd97dd440bf5be14e9cc949")},
	{name: "MinTokenAmountUpdated", signature: "MinTokenAmountUpdated(bool,uint128)", topic0: MustHash("0x7ac94aada8decc57743bac95f83fa7c333baba052385804d70e1d01c761413c0")},
	{name: "Mint", signature: "Mint(address,address,uint128,uint128,uint256,bool)", topic0: MustHash("0xdd1fc107ed98370699dcc89f9f4f02143aa0eab7d9c02105188cfdc1ea7bb165")},
	{name: "MultiLoans", signature: "MultiLoans(address,uint256[],uint128)", topic0: MustHash("0x519726ce3fd01caddd3e524f58b99f358e7a312175c375ac5f4e9e9f110b1ebe")},
	{name: "NoncesInvalidated", signature: "NoncesInvalidated(address,uint256,uint256)", topic0: MustHash("0x41a696ce0dbffb78931eef7ecfa24d3ab6270c8a321cc6564df24b38f16c4e4f")},
	{name: "OracleSync", signature: "OracleSync(uint256,uint256,uint256,uint256,uint256,uint256)", topic0: MustHash("0x638ebe23e70fb0c06f0bd3b904ab88e8847cc277ecf6fa308370dedb062292fe")},
	{name: "OrderCancelled", signature: "OrderCancelled(address,uint256,(uint256,bool,bool,bool,uint128,uint256,uint128,uint128,uint128))", topic0: MustHash("0xad68cac393f7e2ce613355982ef7a5adc1d38bcbe9500b3bd31daecc37247893")},
	{name: "OrderCollected", signature: "OrderCollected(address,uint256,(uint256,bool,bool,uint256,uint256,bool,uint128,uint256,uint256,uint256,uint256))", topic0: MustHash("0x3bb98f8b25ee98102fb100c39c28e3202f07b6fe387c3b64460c51a6431262ec")},
	{name: "OrderFilled", signature: "OrderFilled(uint256,(bool,bool,uint256,uint256,uint256,uint256,bool,uint256,uint256,uint256,uint256))", topic0: MustHash("0xddcf734117ac55fb6c556a9c19b580e8aa8c89be5ad4838462f6965568865e1a")},
	{name: "OrderFlipped", signature: "OrderFlipped(int24,bool,uint128,uint128,uint232)", topic0: MustHash("0x7797b54d2140319b3c32233b120a7eb3f5542c5fee90acfbb04d18556b6bb448")},
	{name: "OrderOwnershipTransferred", signature: "OrderOwnershipTransferred(uint256,address,address)", topic0: MustHash("0x619ed67586af0cac6762398159b5d8191a3547e610766f45f41766c5fcf4ad63")},
	{name: "OrderPlaced", signature: "OrderPlaced(address,uint256,(bool,bool,uint256,uint256,uint128,uint256,uint256,uint256,uint256,uint128,uint128,uint256,uint256,uint256,uint256,uint256,uint256,uint256,uint256))", topic0: MustHash("0xe73017f2fabf0bbff329037d9d2122f2f7ed3259615f5f14b231263e9e4db633")},
	{name: "OutputOwedUpdated", signature: "OutputOwedUpdated(uint256,bool,bool,uint256)", topic0: MustHash("0xf86e391df3a663b688d609739c387bbbb6ee22aa5df83c2cfd7370502324f555")},
	{name: "PausedMaskUpdated", signature: "PausedMaskUpdated(uint64)", topic0: MustHash("0xa136bf487a14ccaa0db382348be971cbba8c02907f6a3b6276ea72aa8c5b158d")},
	{name: "PriceDecayUpdated", signature: "PriceDecayUpdated(uint64)", topic0: MustHash("0x24f242e149d9392f43996963672d75f516ff1433d82da07b2225a00d76cc4a59")},
	{name: "ProtocolFeeThresholdsUpdated", signature: "ProtocolFeeThresholdsUpdated(uint256,uint256)", topic0: MustHash("0x6a1c0bf6a4eecb981b175bdf3584da1ef8d8cc8e1e774a5b6f8a3b0b6ef491a3")},
	{name: "ProtocolFeesDistributed", signature: "ProtocolFeesDistributed(address,uint128,uint128,uint128,uint128)", topic0: MustHash("0x88d74f98150f9da8177f1c977bde83fe56729d6bfac1a71e99f32c49f0dae34b")},
	{name: "RepegCommitted", signature: "RepegCommitted(uint256,uint256,uint256,uint256,uint256,uint256)", topic0: MustHash("0x26b358eeffe6a27ac2a5c20bf7d2a4607a244afd7e252d3257e9bbac94cc9548")},
	{name: "RepegDonated", signature: "RepegDonated(address,uint128,uint128,uint256,uint256)", topic0: MustHash("0x6238055c1df04e5ff0ce92570eda7fad8a443138cf6404e7186f047a1beecd15")},
	{name: "RepegForced", signature: "RepegForced(uint256,uint256,uint256,uint256,uint256,uint256,uint256)", topic0: MustHash("0x55a2f065f605629ebdd98aa44d8d0b6b22d3241964ae2f4b4332ab1dcb9d50ab")},
	{name: "RepegParamsUpdated", signature: "RepegParamsUpdated(uint64,uint64,uint64)", topic0: MustHash("0x8dfec55644171378e36f064f7289af79f4df507a93fbe7b148cf20802fc7cae3")},
	{name: "ReserveSync", signature: "ReserveSync(uint128,uint128,uint256)", topic0: MustHash("0x7c8f2e990134057a61186d5bfbf6a2bf9fcd087991bba2a827877569a1c9e5c1")},
	{name: "SharesSync", signature: "SharesSync(bool,uint128,uint256,uint128)", topic0: MustHash("0xa2c6493d7525c9d61fbc4be1d62fa0d33eab0cc0c4fab5f9dfb60e7c56391574")},
	{name: "Supplied", signature: "Supplied(address,bool,uint128,uint128)", topic0: MustHash("0x287af051cf80d197f738469ced4aa46735ffa2a121a947db50bb2848936c4b1c")},
	{name: "SupplyTokensSet", signature: "SupplyTokensSet(address,address)", topic0: MustHash("0x4010bdacd123982b5d5d2970bc54b63ce24077d715764b94f0cda2c00a0a4fe9")},
	{name: "SupplyTransferred", signature: "SupplyTransferred(address,address,bool,uint128,uint128)", topic0: MustHash("0x661bb4c9c5e8615bcfa4c7f93aaf11a7a7ef54368959bcefdc1140eaed88d75f")},
	{name: "SurplusAdvanceUpdated", signature: "SurplusAdvanceUpdated(bool,uint128)", topic0: MustHash("0xbd103342b981b41dfc32f6f19c44cf01c0d10ee44dd3ded26ac7601896e2fd71")},
	{name: "SurplusSkimmed", signature: "SurplusSkimmed(bool,address,uint256)", topic0: MustHash("0x254cc1bd728823dec272cc49071498b0174ddbe1f7bfe4755658eaf05f0d093e")},
	{name: "Swap", signature: "Swap(address,address,(bool,uint128,uint128,uint24,uint128,uint128,uint128,uint256,uint256,uint256))", topic0: MustHash("0xd035b6a5968d28eed6d7c6beff7363c5613d8e529b7b753bf2423c5f799ad2a0")},
	{name: "SwapPriceToleranceBpsUpdated", signature: "SwapPriceToleranceBpsUpdated(uint16)", topic0: MustHash("0xc49ea3ccf1787729dfaf0f2295233e7604a8467bc8a9b6d7ea460ce2309b3414")},
	{name: "TickBufferUpdated", signature: "TickBufferUpdated(int16)", topic0: MustHash("0x06ead90b49d7da9cafc5068da4cc8798f6c6c9d1cdb357769485fa93fe6d62a2")},
	{name: "TickDataUpdated", signature: "TickDataUpdated(uint256,bool,uint256,uint128,uint128,uint128,uint128,uint256)", topic0: MustHash("0x98bfd36fcc5b1ec045bb0a24b74faf8335a033487788d7608722bd00380fc4fc")},
	{name: "TickFilled", signature: "TickFilled(address,bool,int24,uint128,uint128,address)", topic0: MustHash("0x5465a7af4ca65b5d56ea129255adca4d9237621169ec9e2d192cad00a031d399")},
	{name: "TickGridSet", signature: "TickGridSet(uint64,int24,int24)", topic0: MustHash("0xf41581ca6a8a76724c7b9b881b15367c9e1287daa8b80e0b3d1501d15fc3dfa7")},
	{name: "TickRangeSizeUpdated", signature: "TickRangeSizeUpdated(uint16)", topic0: MustHash("0xcb3c6a8fb3a0c87da10ff604a0561927c94112468215530a76eb396c306b615f")},
	{name: "Unsupplied", signature: "Unsupplied(address,bool,uint128,uint256,uint128,uint128)", topic0: MustHash("0xb50e14d93021fa74ae683ac34611a1b11c374235351e746dbc59caaf16a70a6c")},
	{name: "UtilizationFeeUpdated", signature: "UtilizationFeeUpdated(uint24,uint16)", topic0: MustHash("0xc64ac4484896f305b2f0611c0c7817fd4505181e9f4712133e207af1d7fce667")},
	{name: "YieldFronted", signature: "YieldFronted(bool,uint8,uint128,int128)", topic0: MustHash("0xa7bcd281708ee8ae58722760c954b3a5ac67f097bfffa31018f95fcafa1ef8e6")},
}

// tickSources says where each tick-naming event carries its tick.
var tickSources = [...]tickSource{
	{event: "OrderPlaced", topic0: MustHash("0xe73017f2fabf0bbff329037d9d2122f2f7ed3259615f5f14b231263e9e4db633"), word: 2, tickID: true},            // data.bucketTickId
	{event: "OrderCancelled", topic0: MustHash("0xad68cac393f7e2ce613355982ef7a5adc1d38bcbe9500b3bd31daecc37247893"), word: 0, tickID: true},         // data.bucketTickId
	{event: "OrderFilled", topic0: MustHash("0xddcf734117ac55fb6c556a9c19b580e8aa8c89be5ad4838462f6965568865e1a"), topic: 1, tickID: true},           // bucketTickId
	{event: "OrderFlipped", topic0: MustHash("0x7797b54d2140319b3c32233b120a7eb3f5542c5fee90acfbb04d18556b6bb448"), topic: 1, tickID: false},         // tick
	{event: "FlipCellUpdated", topic0: MustHash("0x7fd941fd332a5ab2107b77aaef158f24a07dcea0ffce6db607462683e82e38f4"), topic: 1, tickID: false},      // tick
	{event: "LiquidityDeposited", topic0: MustHash("0x9ebc87034089ff77fb6762f82e2dd4ee9b6d444420098beaee21c64f930d93ad"), topic: 2, tickID: false},   // tick
	{event: "LiquidityRedeemed", topic0: MustHash("0x099c13021039084534c8d92d1bacac5f2ecf1e98f6320c46b128425ff8b1997c"), topic: 2, tickID: false},    // tick
	{event: "LiquidityTransferred", topic0: MustHash("0xc8fb24ca917ee5e56185d867ba0318bf4e08ae273ec78dacc03494dc1f800a05"), topic: 3, tickID: false}, // tick
	{event: "ExecBucketUpdated", topic0: MustHash("0xcf6a1ff36466eb7a4ce22d64e790023a5cd60703a5270709c11daab06d7ce3ea"), topic: 1, tickID: true},     // bucketTickId
	{event: "ExecBucketPotUpdated", topic0: MustHash("0x858216cbc382e424c492c3b39a45dbfd27887bcc82930bb50ae28978f529702a"), topic: 1, tickID: true},  // bucketTickId
	{event: "ExecBucketRescaled", topic0: MustHash("0xac7a3699988146912f9166691bdff07bcfeab5c1772b38d01f2379f38f9eae6f"), topic: 1, tickID: true},    // bucketTickId
	{event: "OutputOwedUpdated", topic0: MustHash("0xf86e391df3a663b688d609739c387bbbb6ee22aa5df83c2cfd7370502324f555"), topic: 1, tickID: true},     // bucketTickId
	{event: "Loan", topic0: MustHash("0x4cc7f6c42ec84b62c3057f7f9ed115f8aaa209b70cd7bdcd3adc058c5577c76a"), word: 1, tickID: true},                   // data.tickId
	{event: "LoanTickMoved", topic0: MustHash("0xe77b445d07825d0f3788917f7b407cbcac7d5e66a8b53a2a2b86c82978fb7f9b"), word: 1, tickID: true},          // data.fromTickId
	{event: "LoanTickMoved", topic0: MustHash("0xe77b445d07825d0f3788917f7b407cbcac7d5e66a8b53a2a2b86c82978fb7f9b"), word: 2, tickID: true},          // data.toTickId
	{event: "LiquidatedTick", topic0: MustHash("0x8387e95489ab43aa5cd9a263a3f786386f79ce27a123e4cffce8615a61f33bec"), topic: 1, tickID: true},        // tickId
	{event: "TickDataUpdated", topic0: MustHash("0x98bfd36fcc5b1ec045bb0a24b74faf8335a033487788d7608722bd00380fc4fc"), topic: 1, tickID: true},       // tickId
}

// topicPairCreated is IUniPoolFactory's PairCreated(address,address,address,uint24,uint256,uint256):
// token0, token1 indexed; pair, tier, salt, totalPairs in the data.
var topicPairCreated = MustHash("0x74f2374a1f2a41ab87b88a9acc84e3e543fc904bc59666cfa2bafd458e3ba893")

// topicUpgraded is OpenZeppelin 5.4's UpgradeableBeacon Upgraded(address), the beacon's only
// way to change the implementation every pair runs.
var topicUpgraded = MustHash("0xbc7cd75a20ee27fd9adebab32041f755214dbc6bffa90cc0225b39da2e5c2d3b")

// topicTransfer is ERC-20's Transfer(address,address,uint256): a token moving to or from a pair changes its balanceOf,
// a donation included (no pair log).
var topicTransfer = MustHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")
