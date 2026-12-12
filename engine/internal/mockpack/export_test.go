package mockpack

// LeaksForTest lets the external test package call the unexported leaks check.
// It reports whether a string still holds a credential or personal shape.
var LeaksForTest = leaks

// FakeParts lets the external test package join fake secret parts at run time,
// the way the internal tests do, so no literal has the shape of a real key.
var FakeParts = fakeParts
