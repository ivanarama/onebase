package format1c

// Bool returns the text of a Boolean value in a 1C presentation.
func Bool(value bool) string {
	if value {
		return "Да"
	}
	return "Нет"
}

// DisplayValue localizes typed booleans at presentation boundaries.
// Data types such as strings and numbers pass through as-is.
func DisplayValue(value any) any {
	if b, ok := value.(bool); ok {
		return Bool(b)
	}
	return value
}
