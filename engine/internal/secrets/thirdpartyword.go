package secrets

// IsThirdPartyWord reports whether a name token names a vendor or a credential
// shape that someone outside the application issues.
//
// Detection uses it to leave a vendor's variable unset when the vendor is not
// in its catalog. It reads the same table Synthesizable reads, so a name this
// refuses to generate is also a name the draft refuses to set.
func IsThirdPartyWord(token string) bool {
	return thirdPartyTokens[token]
}
