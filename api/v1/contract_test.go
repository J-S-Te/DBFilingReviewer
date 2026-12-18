package v1

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractionContractValidationAndEmptyPrecision(t *testing.T) {
	valid := ExtractionRequest{ContractVersion: ExtractionContract, MaterialKind: "filing_form", FormatScope: ExtractionFormatDOCX2025,
		ObjectHints: []ExtractionObjectHint{{Ref: "object:1", Name: "合成系统"}}}
	if err := ValidateExtractionRequest(valid); err != nil {
		t.Fatal(err)
	}
	invalid := []ExtractionRequest{
		{ContractVersion: "extraction.v2", MaterialKind: "filing_form", FormatScope: ExtractionFormatDOCX2025},
		{ContractVersion: ExtractionContract, MaterialKind: "audit", FormatScope: ExtractionFormatDOCX2025},
		{ContractVersion: ExtractionContract, MaterialKind: "filing_form", FormatScope: "pdf"},
		{ContractVersion: ExtractionContract, MaterialKind: "filing_form", FormatScope: ExtractionFormatDOCX2025, ObjectHints: []ExtractionObjectHint{{Ref: "bad ref"}}},
		{ContractVersion: ExtractionContract, MaterialKind: "filing_form", FormatScope: ExtractionFormatDOCX2025, ObjectHints: []ExtractionObjectHint{{Ref: "same"}, {Ref: "same"}}},
		{ContractVersion: ExtractionContract, MaterialKind: "filing_form", FormatScope: ExtractionFormatDOCX2025, ObjectHints: []ExtractionObjectHint{{Ref: "a", Name: " line\nbreak"}}},
	}
	for _, in := range invalid {
		if ValidateExtractionRequest(in) == nil {
			t.Errorf("无效取证件应被拒绝: %+v", in)
		}
	}
	tooMany := valid
	tooMany.ObjectHints = nil
	for i := 0; i <= MaxExtractionHints; i++ {
		tooMany.ObjectHints = append(tooMany.ObjectHints, ExtractionObjectHint{Ref: "ref" + strings.Repeat("x", i%2) + string(rune('a'+i%26)) + strings.Repeat("y", i/26)})
	}
	if ValidateExtractionRequest(tooMany) == nil {
		t.Fatal("过多对象线索应被拒绝")
	}
	raw, err := json.Marshal(ExtractionEvidence{})
	if err != nil || string(raw) != `{"precision":""}` {
		t.Fatalf("无法定位必须显式输出空精度: %s %v", raw, err)
	}
}
