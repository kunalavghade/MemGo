package storage

const ownFields = 3

func ScalarMetadata(metadata map[string]any) map[string]any {
	scalars := make(map[string]any, len(metadata)+ownFields)
	for key, value := range metadata {
		switch value.(type) {
		case string, bool, int, int64, float64:
			scalars[key] = value
		}
	}
	return scalars
}
