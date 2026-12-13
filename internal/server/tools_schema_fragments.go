package server

// Shared JSON-schema builders for tool input schemas (Round 3 M32). Each
// returns a FRESH map so callers never alias shared mutable state. Builders
// whose description is optional leave the "description" key out when it is
// empty, so a property stays exactly as terse as it was declared.

// schemaObject is a tool input schema: an object with these properties and,
// when given, the required property names.
func schemaObject(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// schemaStr is a string property with the given description.
func schemaStr(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// schemaTime is an RFC3339 date-time string property.
func schemaTime(description string) map[string]any {
	return map[string]any{"type": "string", "format": "date-time", "description": description}
}

// schemaEnum is a string property limited to values, with an optional default.
func schemaEnum(description, def string, values ...string) map[string]any {
	schema := map[string]any{"type": "string", "enum": values}
	if def != "" {
		schema["default"] = def
	}
	return described(schema, description)
}

// schemaFormat is the text/json response format switch.
func schemaFormat(description string) map[string]any {
	return schemaEnum(description, "text", "text", "json")
}

// schemaMemoryType is the memory type filter that also accepts "all".
func schemaMemoryType(description string) map[string]any {
	return schemaEnum(description, "all", "episodic", "semantic", "procedural", "working", "all")
}

// schemaBool is a boolean property with its default.
func schemaBool(def bool, description string) map[string]any {
	return described(map[string]any{"type": "boolean", "default": def}, description)
}

// schemaLimit is a result-count property from 1 to max.
func schemaLimit(max, def int, description string) map[string]any {
	return described(map[string]any{"type": "integer", "minimum": 1, "maximum": max, "default": def}, description)
}

// schemaStrList is an array-of-strings property.
func schemaStrList(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
}

// schemaStrMap is an object property whose values are strings.
func schemaStrMap(description string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": description}
}

// schemaTags is the shared "Additional tags" array-of-strings property.
func schemaTags() map[string]any { return schemaStrList("Additional tags") }

// schemaImportance is the shared importance property (0..1) with a per-tool default.
func schemaImportance(def float64) map[string]any {
	return map[string]any{"type": "number", "minimum": 0, "maximum": 1, "default": def}
}

func schemaContext() map[string]any  { return schemaStr("Project, task, or service context") }
func schemaService() map[string]any  { return schemaStr("Service or component name") }
func schemaSeverity() map[string]any { return schemaStr("Severity label such as sev1 or sev2") }

// described adds the description to schema unless it is empty.
func described(schema map[string]any, description string) map[string]any {
	if description != "" {
		schema["description"] = description
	}
	return schema
}
