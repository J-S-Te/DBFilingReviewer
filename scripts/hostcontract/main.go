// Command hostcontract 从审核服务生成平台可独立编译的回执及只读展示契约。
// 平台可离线查看历史、脱敏、校验回执、绑定批注和定位原文，不包含审核执行入口。
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// 仅显式开放页面和业务库所需的回执、历史适配、导航与审批意见匹配。
const roots = `
 CorrectionRequest CorrectionReport
 AuditConclusion AuditSubcheck BatchProgress CatalogFailure ComprehensiveItem ComprehensiveReview ComprehensiveReview.NeedsPublication Usage.UnsentCatalogFailure
 Coverage CoverageGap Coverage.Add Coverage.CheckpointVerified DirectoryAuditRecord Document Evidence Issue IssueReviewLocation
 GapKindBudgetSkipped GapKindUnreadable GapKindVisualUnverified MaterialReview ModelCallContent
 ModelCallMessage ModelCallTrace ModelPendingCheck ModelReviewReceipt QualityFinding QualityRange
 QualityReview Result Rule RuleExecution Unit Usage VisualRecheckTarget VisualRecheckTarget.MatchesGap
 WordEvidenceAnchor WindowReviewCoverage WindowReviewObligation
 ComparingMaterials ObservingImages ReviewingMaterials SummarizingReview SystemInformationRuleID
 LegacyIdentityRuleID LegacyIdentityRuleTitle UnitInformationRuleID AuthorizationLetter ExpertOpinion
 TargetImagesAuthorized WithTargetImageAuthorization FilingLevel HasDirectQuote HasRule HasSealFormatProof
 IdentifyIssue IsIncompleteRuleMessage IssueScopeViolation IssueStableKey MatchIssueDecisions
 AttachIssueReviewLocations ConsolidateAuditIssues NavigationLine ProvenInitialCrossChecks RedactIssue Rules
`

// promptTextValue 用途 读取已抽取为内嵌文本的提示词正式值，保持导航契约不变。
// 参数 obj 为审核包里的提示词声明对象。
// 返回值 提示词全文；仍为常量的旧形态也能读取。
func promptTextValue(obj types.Object) string {
	if value, ok := obj.(*types.Const); ok {
		return constant.StringVal(value.Val())
	}
	data, err := os.ReadFile("internal/filingaudit/prompts/classification_report_review_prompt.txt")
	if err != nil {
		panic(err)
	}
	return string(data)
}

// main 用途 在审核仓库根目录以标准输出生成可再现的 Go 客户端视图。
// 参数 无。
// 返回值 无，源码不再满足契约或引入执行引擎时失败。
func main() {
	fset := token.NewFileSet()
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
	var files []*ast.File
	entries, err := os.ReadDir("internal/filingaudit")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, "internal/filingaudit/"+e.Name(), nil, parser.ParseComments)
		if err != nil {
			panic(err)
		}
		files = append(files, file)
	}
	config := types.Config{Importer: dependencies(fset)}
	pkg, err := config.Check("dbfilingreviewer/internal/filingaudit", fset, files, info)
	if err != nil {
		panic(err)
	}
	view := projection{info: info, decls: map[types.Object]ast.Decl{}, included: map[ast.Decl]bool{}}
	view.includePDFStatus(fset)
	for _, f := range files {
		for _, decl := range f.Decls {
			view.register(decl)
		}
	}
	for _, name := range strings.Fields(roots) {
		a, b, method := strings.Cut(name, ".")
		obj := pkg.Scope().Lookup(a)
		if method {
			obj, _, _ = types.LookupFieldOrMethod(obj.Type(), true, pkg, b)
		}
		if obj == nil {
			panic(name)
		}
		view.include(obj)
	}
	view.print(fset)
}

// dependencies 用途 在模块模式下使用标准 Go 工具解析源包真实依赖。
// 参数 fset 为源码位置表。
// 返回值 使用本机 Go 构建产物的类型导入器。
func dependencies(fset *token.FileSet) types.Importer {
	list, err := exec.Command("go", "list", "-deps", "-export", "-f", "{{.ImportPath}} {{.Export}}", "./internal/filingaudit").Output()
	if err != nil {
		panic(err)
	}
	paths := map[string]string{}
	for _, l := range strings.Split(string(list), "\n") {
		p, e, _ := strings.Cut(l, " ")
		paths[p] = e
	}
	return importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(paths[path]) })
}

type projection struct {
	info     *types.Info
	decls    map[types.Object]ast.Decl
	order    []ast.Decl
	included map[ast.Decl]bool
	imports  []string
}

// includePDFStatus 用途 复用公开协议中的逐件解析摘要，避免宿主依赖审核服务的 API 包。
// 参数 fset 为生成器共用的源码位置表。
// 返回值 无，未找到独立的公开定义时停止生成。
func (v *projection) includePDFStatus(fset *token.FileSet) {
	file, err := parser.ParseFile(fset, "api/v1/contract.go", nil, parser.ParseComments)
	if err != nil {
		panic(err)
	}
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE || len(group.Specs) != 1 {
			continue
		}
		if group.Specs[0].(*ast.TypeSpec).Name.Name == "PDFParseStatus" {
			v.order = append(v.order, group)
			v.included[group] = true
			return
		}
	}
	panic("缺少公开的 PDFParseStatus 定义")
}

// projectPDFFields 用途 移除仅在本次审核中存在的解析数据，保留公开摘要和页面锚点。
// 参数 spec 为审核包的类型声明。
// 返回值 无，直接调整待输出的语法树。
func projectPDFFields(spec *ast.TypeSpec) {
	record, ok := spec.Type.(*ast.StructType)
	if !ok {
		return
	}
	record.Fields.List = slices.DeleteFunc(record.Fields.List, func(field *ast.Field) bool {
		if len(field.Names) != 1 {
			return false
		}
		switch spec.Name.Name + "." + field.Names[0].Name {
		case "Document.PDFReceipt", "Document.ParsedPDF", "Document.PDFMemberID", "Document.PDFInitialJob", "Line.PDFRawText":
			return true
		case "Coverage.PDFParses":
			field.Type.(*ast.ArrayType).Elt = ast.NewIdent("PDFParseStatus")
		}
		return false
	})
}

// privatePDFBranch 用途 排除 evidenceAt 中仅审核器持有解析原件时才可执行的取证分支。
// 参数 stmt 为取证方法的顶层语句。
// 返回值 仅当条件为解析原件非空且没有其他分支时返回真。
func privatePDFBranch(stmt ast.Stmt) bool {
	branch, ok := stmt.(*ast.IfStmt)
	if !ok || branch.Else != nil || branch.Init != nil {
		return false
	}
	condition, ok := branch.Cond.(*ast.BinaryExpr)
	if !ok || condition.Op != token.NEQ {
		return false
	}
	field, ok := condition.X.(*ast.SelectorExpr)
	right, ident := condition.Y.(*ast.Ident)
	return ok && field.Sel.Name == "ParsedPDF" && ident && right.Name == "nil"
}

// register 用途 按对象身份索引声明，避免同名字段误引入其他模块。
// 参数 d 为原包的顶层声明。
// 返回值 无，保留源文件次序。
func (v *projection) register(d ast.Decl) {
	switch q := d.(type) {
	case *ast.GenDecl:
		if q.Tok == token.IMPORT {
			return
		}
		for _, item := range q.Specs {
			switch spec := item.(type) {
			case *ast.TypeSpec:
				projectPDFFields(spec)
				v.decls[v.info.Defs[spec.Name]] = d
			case *ast.ValueSpec:
				for _, name := range spec.Names {
					v.decls[v.info.Defs[name]] = d
					if name.Name == "classificationReportReviewPrompt" {
						// 导航只需章节标题，模型指令不属于客户端。
						value := promptTextValue(v.info.Defs[name])
						lines := regexp.MustCompile("(?m)^R(?:0[1-9]|1[0-4]) .+? →").FindAllString(value, -1)
						if len(lines) != 14 {
							panic("报告导航目录已变化")
						}
						spec.Values = []ast.Expr{&ast.BasicLit{Kind: token.STRING, Value: fmt.Sprintf("%q", strings.Join(lines, "\n"))}}
						// 提示词已抽为内嵌文本，投影仍只保留章节标题常量。
						spec.Type = nil
						q.Tok = token.CONST
						q.Doc = nil
						continue
					}
					if q.Doc == nil {
						continue
					}
					for _, c := range q.Doc.List {
						embed := strings.TrimSpace(strings.TrimPrefix(c.Text, "//go:embed "))
						if !strings.HasPrefix(embed, "prompts/") {
							continue
						}
						raw, err := os.ReadFile("internal/filingaudit/" + embed)
						if err != nil {
							panic(err)
						}
						if strings.ContainsAny(string(raw), "`") {
							panic("提示词包含反引号，需改为常引用字面量")
						}
						spec.Values = []ast.Expr{&ast.BasicLit{Kind: token.STRING, Value: "`" + string(raw) + "`"}}
						spec.Type = nil
						q.Tok = token.CONST
						q.Doc = nil
						break
					}
				}
			}
		}
	case *ast.FuncDecl:
		if q.Name.Name == "evidenceAt" && q.Recv != nil {
			q.Body.List = slices.DeleteFunc(q.Body.List, privatePDFBranch)
		}
		v.decls[v.info.Defs[q.Name]] = d
	}
	v.order = append(v.order, d)
}

// include 用途 仅沿显式视图使用的类型、常量、方法和展示逻辑递归取依赖。
// 参数 obj 为已解析的包对象。
// 返回值 无，遇到模型、文档解析或审核入口直接拒绝生成。
func (v *projection) include(obj types.Object) {
	if p, ok := obj.(*types.PkgName); ok {
		path := p.Imported().Path()
		if !slices.Contains(v.imports, path) {
			v.imports = append(v.imports, path)
		}
		return
	}
	d := v.decls[obj]
	if d == nil || v.included[d] {
		return
	}
	switch obj.Name() {
	case "Evaluate", "AuditCoverage", "ModelClient", "DeepSeek", "Parse", "PlanAuditSubchecks", "PublishTerminalAuditIssues", "ReviewCheckpoints":
		panic("不允许平台引入审核执行逻辑 " + obj.Name())
	}
	v.included[d] = true
	ast.Inspect(d, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			v.include(v.info.Uses[id])
		}
		return true
	})
}

// print 用途 生成固定顺序、格式化的独立回执视图。
// 参数 fset 为原包的源码位置信息。
// 返回值 无，生成失败时不输出半份文件。
func (v *projection) print(fset *token.FileSet) {
	var out bytes.Buffer
	fmt.Fprintln(&out, "// Code generated by DBFilingReviewer/scripts/hostcontract. DO NOT EDIT.\npackage filingcontract\nimport (")
	slices.Sort(v.imports)
	for _, k := range v.imports {
		if k == "net/http" || k == "os/exec" || k == "dbfilingreviewer/internal/dbfpclient" ||
			k == "dbfilingreviewer/api/v1" {
			panic(k)
		}
		fmt.Fprintf(&out, "%q\n", strings.ReplaceAll(k, "dbfilingreviewer/", "grade-business/"))
	}
	fmt.Fprintln(&out, ")")
	for _, d := range v.order {
		if !v.included[d] {
			continue
		}
		if err := format.Node(&out, fset, d); err != nil {
			panic(err)
		}
		fmt.Fprint(&out, "\n\n")
	}
	source, err := format.Source(out.Bytes())
	if err != nil {
		panic(err)
	}
	if _, err = os.Stdout.Write(source); err != nil {
		panic(err)
	}
}
