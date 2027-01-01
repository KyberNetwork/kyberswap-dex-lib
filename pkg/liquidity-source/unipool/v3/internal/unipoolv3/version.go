package unipoolv3

// ImplementationCodehash is extcodehash of the pair implementation this package ports. A tracker hands a state to
// this package only when the pair's beacon serves code with this hash: any other implementation is a new version of
// the package, never simulated with this one.
const ImplementationCodehash = "0xd1fd7ef7ff9b8fbafd3ce61c9d97156c74ab6b58d7ec1595de62a886ff54f27d"

// ProxyCodehash is extcodehash of a pair's own code, the beacon proxy the factory deploys, which runs the code its beacon
// serves. A tracker hands a state to this package only for a pair with this code.
const ProxyCodehash = "0x9d04950d274719d6657428f13a4015a3764c70a3e8e3848fdde4c38182d445d2"
