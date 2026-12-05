package builtins

func spellcheckDescriptor() Descriptor {
	provider := aspellProvider()
	d := function("spellcheck", Ambient, provider, 1, 1, 2)
	// Leave the historical bytecode ID unused when no dictionary is usable.
	d.unavailable = provider == nil
	return d
}
