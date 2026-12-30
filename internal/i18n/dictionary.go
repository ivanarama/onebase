package i18n

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// DecodeDictionary проверяет ключи в пределах одного плоского словаря.
// Один ключ в разных ярусах допустим, а внутри файла Unmarshal молча
// перезаписал бы первый перевод последним.
func DecodeDictionary(data []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if start != json.Delim('{') {
		return nil, fmt.Errorf("ожидался JSON-объект словаря")
	}
	dict := make(map[string]string)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("ожидался строковый ключ словаря")
		}
		if _, exists := dict[key]; exists {
			return nil, fmt.Errorf("повтор ключа %q", key)
		}
		var value string
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("ключ %q: %w", key, err)
		}
		dict[key] = value
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("лишние данные после словаря")
	}
	return dict, nil
}
