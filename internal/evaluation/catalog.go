package evaluation

import (
	"encoding/json"
	"strings"
)

// Capture is one stored session model, plus the hook fields that identify
// the ACP catalog entry when the agent sent them.
type Capture struct {
	Tool    string
	Model   string
	ModelID string
	Params  string
}

// ModelsFromCaptures turns stored session models into ACP catalog ids.
// The alias map sends a hook display name, such as grok-4.7-high, to the
// catalog id built from model_id and model_params. Rows should already be
// ordered by how often they appear.
func ModelsFromCaptures(rows []Capture) (map[string][]string, map[string]map[string]string) {
	models := map[string][]string{}
	alias := map[string]map[string]string{}
	seen := map[string]map[string]bool{}
	for _, row := range rows {
		tool := strings.TrimSpace(row.Tool)
		if tool == "" {
			continue
		}
		slug := strings.TrimSpace(row.Model)
		id := catalogID(row.ModelID, row.Params)
		if id == "" {
			if slug == "" || strings.EqualFold(slug, "unknown") {
				continue
			}
			id = slug
		}
		if seen[tool] == nil {
			seen[tool] = map[string]bool{}
		}
		if !seen[tool][id] {
			seen[tool][id] = true
			models[tool] = append(models[tool], id)
		}
		if slug != "" && slug != id && !strings.EqualFold(slug, "unknown") {
			if alias[tool] == nil {
				alias[tool] = map[string]string{}
			}
			if _, ok := alias[tool][slug]; !ok {
				alias[tool][slug] = id
			}
		}
	}
	return models, alias
}

func catalogID(modelID, paramsJSON string) string {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" || strings.EqualFold(modelID, "unknown") {
		return ""
	}
	var params []struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if strings.TrimSpace(paramsJSON) != "" {
		_ = json.Unmarshal([]byte(paramsJSON), &params)
	}
	parts := make([]string, 0, len(params))
	for _, p := range params {
		key := strings.TrimSpace(p.ID)
		if key == "" {
			continue
		}
		parts = append(parts, key+"="+strings.TrimSpace(p.Value))
	}
	if len(parts) == 0 {
		return modelID
	}
	return modelID + "[" + strings.Join(parts, ",") + "]"
}
