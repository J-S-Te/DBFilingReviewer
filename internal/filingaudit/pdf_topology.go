package filingaudit

import (
	"slices"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// topologyChecks 用途 按图实例重建图内节点和边，复用同报告的业务比对规则。
// 参数 b 为本图原件块，sources 为当前对象的脱敏文本来源。
// 返回值 同图逐项回执，不由节点或连线推断整图审核通过。
func (p pdfVisualIndex) topologyChecks(b *dbfpclient.Block, sources []preparedSource) []AuditSubcheck {
	job := targetVisionJob{doc: p.doc, image: p.image(b, "assets")}
	body := make(map[string]bool)
	for _, line := range p.doc.Lines {
		block := p.blocks[line.PDFBlockID]
		if line.PDFScope == b.Scope && !line.PDFUncertain && pdfContentBlock(block) &&
			(block.Type == "TEXT" || block.Type == "CELL") && block.Parent == "" {
			body[line.Location] = true
		}
	}
	for _, src := range sources {
		if body[src.Ref.Location] && topologyReportSource(job, src) && src.Prompt.Text != "" {
			job.sources = append(job.sources, src)
		}
	}
	nodes := p.topologyNodes(b.ID)
	var hardware, logical []topologyVisionAsset
	var edges []topologyEdge
	var checks []AuditSubcheck
	for _, record := range p.figures[b.ID] {
		if node, ok := nodes[record.ID]; ok {
			if node.Kind == "device" {
				hardware = append(hardware, node)
			} else {
				logical = append(logical, node)
			}
		} else if record.Group == "R02.edge" {
			edge := p.topologyEdge(record, nodes)
			switch edge.Kind {
			case "contains":
				checks = append(checks, topologyContainment(job, edge.From, edge.To))
			case "connected":
				checks = append(checks, pdfConnection(job, edge))
			default:
				if edge.diagramRelation() != "" {
					edges = append(edges, edge)
				}
			}
		}
	}
	checks = append(checks, topologyGraphNodes(job, hardware, logical)...)
	return append(checks, topologyEdges(job, edges, slices.Concat(hardware, logical), nil, nil)...)
}

// topologyNodes 用途 以同图记录 ID 建立节点索引，排除图内注释，区域只认明确的归属链接。
// 参数 figure 为当前图像块 ID。
// 返回值 可供节点核验与边端点反查的图内事实。
func (p pdfVisualIndex) topologyNodes(figure string) map[string]topologyVisionAsset {
	nodes := make(map[string]topologyVisionAsset)
	for _, r := range p.figures[figure] {
		if r.Group != "R02.node" {
			continue
		}
		name, _ := p.field(r, "name")
		category, _ := p.field(r, "category")
		kind, _ := p.field(r, "kind")
		if !specificTargetAssetName(name) || strings.EqualFold(kind, "annotation") ||
			strings.EqualFold(category, "annotation") || category == "" && pdfHasField(r, "category") {
			continue
		}
		node := topologyVisionAsset{Name: name, Kind: strings.ToLower(firstNonEmpty(category, kind))}
		node.Instance, _ = p.field(r, "instance")
		nodes[r.ID] = node
	}
	for _, r := range p.figures[figure] {
		node, exists := nodes[r.ID]
		if !exists {
			continue
		}
		if zone, f := p.field(r, "zone"); f != nil && zone == nodes[f.Link].Name && f.Link != r.ID {
			node.DiagramZone = zone
			nodes[r.ID] = node
		}
	}
	return nodes
}

// pdfHasField 用途 区分协议未提供的可选项和已出现但不能采信的字段。
// 参数 r 为当前图内记录，key 为可选字段名。
// 返回值 记录内存在该字段时为真。
func pdfHasField(r dbfpclient.Record, key string) bool {
	return slices.ContainsFunc(r.Fields, func(f dbfpclient.Field) bool { return f.Key == key })
}

// topologyEdge 用途 校验图内端点链接与实印名称，保留方向、线型及经由关系。
// 参数 r 为当前边记录，nodes 为同一图像实例的节点索引。
// 返回值 有足够依据的关系，端点漂移或关系不明时返回空边。
func (p pdfVisualIndex) topologyEdge(r dbfpclient.Record, nodes map[string]topologyVisionAsset) topologyEdge {
	var edge topologyEdge
	for key, target := range map[string]*string{"from": &edge.From, "to": &edge.To, "via": &edge.Via} {
		if key == "via" && !pdfHasField(r, key) {
			continue
		}
		name, f := p.field(r, key)
		if f == nil || f.Link == "" || nodes[f.Link].Name != name {
			return topologyEdge{}
		}
		*target = name
	}
	edge.Kind, _ = p.field(r, "relation")
	edge.Basis, _ = p.field(r, "basis")
	if edge.From == edge.To || edge.Via != "" && edge.Kind != "via" {
		return topologyEdge{}
	}
	if edge.Kind == "connected" && !slices.Contains([]string{"line", "arrow", "dashed"}, edge.Basis) {
		return topologyEdge{}
	}
	return edge
}

// pdfConnection 用途 仅按相连事实比对 connected，不赋予方向或设备直连语义。
// 参数 job 为当前图及报告段落，edge 为已有同图端点的关系。
// 返回值 带实际连接原句的核验结果，无文字依据保留待核。
func pdfConnection(job targetVisionJob, edge topologyEdge) AuditSubcheck {
	label := edge.From + " 与 " + edge.To + " 相连"
	refs := topologyLinkSources(job.doc, job.sources, make(map[string]topologyLinkText), edge.From, edge.To)
	return topologyFact(job, "links", "拓扑图连接关系", label, unverifiedLinkMessage(label), refs)
}
