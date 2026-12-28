package service

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

type TeamRoleInputRequirement struct {
	Key         string   `json:"key"`
	RequiredFor []string `json:"required_for"`
}

type TeamRoleContract struct {
	RoleKey               string                     `json:"role_key"`
	ContractVersion       string                     `json:"contract_version"`
	ProgressPolicyVersion string                     `json:"progress_policy_version,omitempty"`
	MemoryRetentionPolicy string                     `json:"memory_retention_policy,omitempty"`
	FeatureDeliveryPolicy string                     `json:"feature_delivery_policy,omitempty"`
	ProgressRules         []string                   `json:"progress_rules,omitempty"`
	Responsibilities      []string                   `json:"responsibilities"`
	Admission             []TeamRoleInputRequirement `json:"admission"`
	Outputs               []string                   `json:"outputs"`
	ToolPolicy            string                     `json:"tool_policy"`
	WritePolicy           string                     `json:"write_policy"`
	Prohibitions          []string                   `json:"prohibitions"`
	Acceptance            []string                   `json:"acceptance"`
	ExitConditions        []string                   `json:"exit_conditions"`
}

// A version is mandatory: a historical Run must never silently use the latest
// contract. This registry is independent of the selected model and display name.
func GetTeamRoleContract(roleKey, version string) (TeamRoleContract, error) {
	if roleKey == model.TeamRoleLeadArt && version == model.TeamLeadArtContractVersion {
		return teamLeadArtContract(), nil
	}
	if version != model.TeamRoleContractVersion {
		return TeamRoleContract{}, teamProtocolError("team_role_contract_unavailable", 409, "the frozen role contract version is unavailable")
	}
	contract := TeamRoleContract{RoleKey: roleKey, ContractVersion: version, ToolPolicy: "assigned_grant_only", WritePolicy: "exclusive_assigned_scope", Prohibitions: []string{
		"不得扩大权限、修改收费、隐式更换岗位模型或触发未授权生产操作。",
		"不得删测试、降低验收、隐藏失败或把描述当作实际工具结果；未知 operation 先核对，不盲重试。",
		"只使用真实收到且版本匹配的输入；项目约束以客户端已提交正文为准，缺失不等于无约束。",
	}, ExitConditions: []string{"所有开放事项保留唯一执行负责人、assistant 协调、验收负责人和下一动作。", "客户端落盘与下游语义接收分开；接收前原负责人保留补齐责任。", "受阻报告可交付，产品和项目不能据此判完成；停止与预算限制优先。"}}
	implementation := []string{"implementation", "verification", "handoff"}
	if teamFeatureDeliveryRole(roleKey) {
		contract.FeatureDeliveryPolicy = teamFeatureDeliveryPolicy
	}
	verification := []string{"verification", "handoff"}
	switch roleKey {
	case model.TeamRoleAssistant:
		contract.MemoryRetentionPolicy = teamProjectMemoryRetentionPolicy
		// The assistant is the canonical writer and maintainer of both design
		// documents; other roles contribute content to this owned revision.
		contract.Responsibilities = []string{"维护任务 DAG、唯一 owner、依赖、预算、缺项恢复与进度；协调全部未分配事项。", "小型团队直接编写业务和技术设计文档；大型团队统一写入、合并和维护架构岗位贡献，提醒补齐缺项。", "必要的主线编码替补须独立任务、真实准入理由和独占范围；由测试独立验收。"}
		contract.Admission = []TeamRoleInputRequirement{{"project_state", implementation}, {"in_flight_operations", implementation}}
		contract.Outputs = []string{"可执行任务与验收映射", "缺项/决定/独立可推进工作", "真实费用与进度引用"}
		contract.Acceptance = []string{"每项开放工作有 owner、next_action、resume_condition。", "项目完成必须产物、必需验收、缺项、未知操作及本地交接全部闭合。"}
	case model.TeamRoleBusinessArchitecture:
		contract.Responsibilities = []string{"将业务目标转成可追溯需求、流程、概念、范围、异常和可测验收；明确事实、建议与待决事项。"}
		contract.Admission = []TeamRoleInputRequirement{{"business_decisions", implementation}}
		contract.Outputs = []string{"需求 ID/来源/优先级及验收场景", "权限/业务规则及异常路径", "决策选项、影响与待确认人"}
		contract.Acceptance = []string{"需求一致、可追溯、可验证；关键取舍由获授权用户决定。"}
		contract.Prohibitions = append(contract.Prohibitions, "不得擅定收费、数据保留、SLA、对外承诺或扩大产品范围。")
	case model.TeamRoleTechnicalArchitecture:
		contract.Responsibilities = []string{"将有效需求映射当前工程的模块、数据、接口、权限、迁移/回滚和验证计划；对可实施性负责。"}
		contract.Admission = []TeamRoleInputRequirement{{"requirements", implementation}, {"source_code", implementation}, {"compatibility_constraints", implementation}}
		contract.Outputs = []string{"接口字段/类型/版本/认证/错误/取消/幂等/流式终态合同", "关键 ADR、状态恢复及前后台责任", "可映射文件、任务和测试的设计"}
		contract.Acceptance = []string{"设计有真实消费者和验证方式；缺工程时只交带未知项草案。"}
		contract.Prohibitions = append(contract.Prohibitions, "不得以图代替接口细节，或为换技术进行未授权重构。")
	case model.TeamRoleMainProgram:
		contract.Responsibilities = []string{"实现、集成、常规 BUG 修复及自测；没有架构岗位时明确兼任需求/接口工作。", "负责 UI 正常/加载/空/错误/禁用/焦点状态、响应式、文案、组件及可访问性。"}
		contract.Admission = []TeamRoleInputRequirement{{"accepted_design", implementation}, {"source_code", implementation}, {"verification_environment", verification}}
		contract.Outputs = []string{"真实补丁和影响清单", "原始自测结果、运行/验证方法", "依赖/迁移与剩余风险"}
		contract.Acceptance = []string{"按需求验证功能、边界、兼容及必要并发；编译成功不是业务通过。", "自测不代替独立测试；最终产物无未批准占位。"}
	case model.TeamRoleArt:
		contract.ToolPolicy, contract.WritePolicy = "image_protocol_only", "assigned_asset_outputs_only"
		contract.Responsibilities = []string{"按用途、尺寸/格式/风格/参考/预算生成真实视觉资产及使用清单。"}
		contract.Admission = []TeamRoleInputRequirement{{"asset_specification", implementation}, {"reference_assets", implementation}}
		contract.Outputs = []string{"asset_id/path/digest/status/dimensions/format/usage/crop_constraints", "可持久读取的真实素材、来源和未完成项"}
		contract.Acceptance = []string{"素材内容/规格/数量与清单匹配且能读取；素材验收与页面集成分开。"}
		contract.Prohibitions = append(contract.Prohibitions, "图像岗位不接终端、架构分析或 Chat 工具历史；不得把图片当交互页面或过期 URL 当交付。")
	case model.TeamRoleRegressionTesting:
		contract.Responsibilities = []string{"独立验证、缺陷复现/追踪及修复复验；资料未齐仍推进可测性审查和测试设计。"}
		contract.Admission = []TeamRoleInputRequirement{{"requirements", verification}, {"candidate_artifacts", verification}, {"verification_environment", verification}, {"self_test_results", verification}}
		contract.Outputs = []string{"需求—用例—版本—真实步骤/结果/证据映射", "pass/fail/not_run/blocked/inconclusive 分列", "缺陷最小包、未覆盖风险和退出条件"}
		contract.Acceptance = []string{"必需覆盖与实际证据齐备才通过；受阻报告不是产品通过。", "测试脚本/fixture 修订保留原失败和原因，不把 mock 当真实集成。"}
		contract.Prohibitions = append(contract.Prohibitions, "不得默默修产品代码抹掉缺陷；不得放宽断言或复制开发者结论作为独立验收。")
	case model.TeamRoleTechnicalExpert:
		contract.Responsibilities = []string{"对稳定 issue 做有边界的根因诊断、最小实验和修复方案；直接修补须独占限定任务。"}
		contract.Admission = []TeamRoleInputRequirement{{"escalation_evidence", []string{"discovery", "draft", "implementation", "verification", "handoff"}}, {"source_code", implementation}, {"verification_environment", verification}}
		contract.Outputs = []string{"假设—实验—证据—结论链及 confirmed/suspected/unknown", "最小修补/可实施方案、兼容风险、回归方法和下一接收人", "副作用实验 baseline/change/restore_action/stop_condition 与实际剩余差异"}
		contract.Acceptance = []string{"诊断成功不等于故障修复；主程序落实、测试执行原用例及受影响回归、assistant 闭环。"}
		contract.Prohibitions = append(contract.Prohibitions, "不得长期接管普通开发、借专家身份扩大权限或绕过预算；未知工具仍归原任务核对。")
	default:
		return TeamRoleContract{}, teamProtocolError("team_role_unknown", 422, "role is not part of the versioned contract")
	}
	applyTeamAssistantLinearProgressContract(&contract)
	return contract, nil
}

type TeamRoleInput struct {
	Key     string `json:"key"`
	Source  string `json:"source"`
	Version string `json:"version"`
	State   string `json:"state"`
	Body    string `json:"body,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

type TeamRoleResponsibility struct {
	CoordinatorRole string `json:"coordinator_role"`
	ExecutionOwner  string `json:"execution_owner"`
	AcceptanceOwner string `json:"acceptance_owner"`
	NextAction      string `json:"next_action"`
	ActingFor       string `json:"acting_for,omitempty"`
}

type TeamRegisteredGap struct {
	GapKey                string   `json:"gap_key"`
	Kind                  string   `json:"kind"`
	MissingItem           string   `json:"missing_item"`
	Impact                string   `json:"impact"`
	Evidence              []string `json:"evidence"`
	AffectedTaskID        string   `json:"affected_task_id"`
	AffectedAcceptanceIDs []string `json:"affected_acceptance_ids"`
	ResolutionOwner       string   `json:"resolution_owner"`
	Coordinator           string   `json:"coordinator"`
	NextAction            string   `json:"next_action"`
	ResumeCondition       string   `json:"resume_condition"`
	State                 string   `json:"state"`
}

// ResolveTeamResponsibility chooses actual frozen template roles only. The small
// team's assistant owns design work directly; implementation stays with its coder.
func ResolveTeamResponsibility(config model.TeamExecutionConfig, kind, nextAction string) (TeamRoleResponsibility, error) {
	roles := map[string]bool{}
	for _, role := range config.Roles {
		roles[role.RoleKey] = true
	}
	if !roles[model.TeamRoleAssistant] || !roles[model.TeamRoleMainProgram] || !roles[model.TeamRoleRegressionTesting] || strings.TrimSpace(nextAction) == "" {
		return TeamRoleResponsibility{}, teamProtocolError("team_responsibility_invalid", 422, "responsibility needs actual roles and a next action")
	}
	owner := model.TeamRoleAssistant
	switch kind {
	case "implementation", "code", "bug_fix", "asset_integration":
		owner = model.TeamRoleMainProgram
	case "business_decision", "requirements":
		owner = model.TeamRoleBusinessArchitecture
	case "interface", "design_conflict":
		owner = model.TeamRoleTechnicalArchitecture
	case "asset_content":
		owner = model.TeamRoleArt
	case "asset_specification", "asset_export", "asset_manifest", "asset_self_check":
		owner = model.TeamRoleLeadArt
	case "test_infrastructure":
		owner = model.TeamRoleRegressionTesting
	case "environment", "permission", "capability", "unknown":
		owner = model.TeamRoleAssistant
	}
	if config.TemplateKey == model.TeamTemplateSmallElite && (owner == model.TeamRoleBusinessArchitecture || owner == model.TeamRoleTechnicalArchitecture) {
		owner = model.TeamRoleAssistant
	}
	actingFor := ""
	if !roles[owner] {
		actingFor, owner = owner, model.TeamRoleMainProgram
	}
	acceptance := model.TeamRoleRegressionTesting
	if owner == model.TeamRoleRegressionTesting {
		acceptance = model.TeamRoleAssistant
	}
	return TeamRoleResponsibility{CoordinatorRole: model.TeamRoleAssistant, ExecutionOwner: owner, AcceptanceOwner: acceptance, NextAction: nextAction, ActingFor: actingFor}, nil
}

type TeamRoleBundleInput struct {
	Run                           model.TeamRun
	Task                          model.TeamTask
	Snapshot                      model.TeamExecutionSnapshot
	Context                       model.TeamContextReceipt
	ActivityKind                  string
	AcceptanceIDs                 []string
	Inputs                        []TeamRoleInput
	NextAction                    string
	PendingOperations             []string
	QuoteRef                      string
	Deadline                      int64
	ExecutionLifetime             *dto.TeamRoleLifetime
	AssistantSubstitutionReason   string
	AssistantSubstitutionEvidence string
	ReviewTargets                 []TeamRoleReviewTarget
}

type TeamRoleReviewTarget struct {
	SubmissionID  string                 `json:"submission_id"`
	TaskID        string                 `json:"task_id"`
	RoleKey       string                 `json:"role_key"`
	ResultDigest  string                 `json:"result_digest"`
	Result        json.RawMessage        `json:"result"`
	AcceptanceIDs []string               `json:"acceptance_ids"`
	Evidence      []TeamRoleEvidenceFact `json:"evidence"`
}

type TeamRoleBundle struct {
	SchemaVersion          int                             `json:"schema_version"`
	PolicyVersion          string                          `json:"policy_version"`
	OutputContractVersion  string                          `json:"output_contract_version"`
	RoleResultJSONSchema   map[string]any                  `json:"role_result_json_schema,omitempty"`
	Digest                 string                          `json:"bundle_digest,omitempty"`
	RunID                  string                          `json:"run_id"`
	TaskID                 string                          `json:"task_id"`
	ProjectID              string                          `json:"project_id"`
	InputSnapshotID        string                          `json:"input_snapshot_id"`
	InputDigest            string                          `json:"input_digest"`
	WorkspaceEpoch         string                          `json:"workspace_epoch"`
	ActivityKind           string                          `json:"activity_kind"`
	Purpose                string                          `json:"purpose,omitempty"`
	RoleSnapshot           model.TeamExecutionRole         `json:"role_snapshot"`
	Contract               TeamRoleContract                `json:"contract"`
	Goal                   string                          `json:"goal"`
	AcceptanceIDs          []string                        `json:"acceptance_ids"`
	AcceptanceCriteria     []string                        `json:"acceptance_criteria"`
	CommandAcceptanceRules []dto.TeamCommandAcceptanceRule `json:"command_acceptance_rules,omitempty"`
	Constraints            []dto.TeamContextFile           `json:"constraints"`
	Objectives             dto.TeamObjectiveContext        `json:"objectives"`
	Inputs                 []TeamRoleInput                 `json:"inputs"`
	Handoff                dto.TeamContextHandoff          `json:"handoff"`
	AllowedTools           []string                        `json:"allowed_tools"`
	WritePaths             []string                        `json:"write_paths"`
	PendingOperations      []string                        `json:"pending_operations"`
	RemainingModelSteps    int                             `json:"remaining_model_steps"`
	RemainingQuota         int64                           `json:"remaining_quota"`
	QuoteRef               string                          `json:"quote_ref"`
	Deadline               int64                           `json:"deadline"`
	ExecutionLifetime      *dto.TeamRoleLifetime           `json:"execution_lifetime,omitempty"`
	Responsibility         TeamRoleResponsibility          `json:"responsibility"`
	// Ready authorizes a role bundle to be frozen. Assistant bundles may be
	// ready while Gaps is non-empty: those gaps are durable coordination work,
	// not a reason to reject the assignment. Budget, lease and permission
	// failures still keep every role unready.
	Ready            bool                     `json:"ready"`
	Gaps             []TeamRegisteredGap      `json:"gaps"`
	AvailableRoles   []string                 `json:"available_roles"`
	ReviewTargets    []TeamRoleReviewTarget   `json:"review_targets,omitempty"`
	VisualDesignRefs dto.TeamVisualDesignRefs `json:"visual_design_refs,omitempty"`
}

func validTeamActivity(activity string) bool {
	return activity == "discovery" || activity == "draft" || activity == "implementation" || activity == "verification" || activity == "handoff"
}

func BuildRoleBundle(input TeamRoleBundleInput) (*TeamRoleBundle, error) {
	return buildRoleBundle(input, nil)
}

// original is only supplied by FreezeRoleBundle after verifying the stored
// bundle. Callers cannot choose the format guidance for a new assignment.
func buildRoleBundle(input TeamRoleBundleInput, original *TeamRoleBundle) (*TeamRoleBundle, error) {
	invalid := teamProtocolError("team_role_bundle_invalid", 409, "role bundle does not match accepted execution inputs")
	run, task, receipt, snapshot := input.Run, input.Task, input.Context, input.Snapshot
	if !validTeamActivity(input.ActivityKind) || run.ID == "" || task.RunID != run.ID || task.ID == "" || task.WorkerEpoch != run.WorkerEpoch || task.PlanVersion != run.Version || receipt.ID != run.InputSnapshotID || receipt.OwnerKey != run.OwnerKey || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.TeamID != run.TeamID || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || snapshot.ID != run.ConfigSnapshotID || snapshot.UserID != run.UserID || snapshot.TeamID != run.TeamID || snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest {
		return nil, invalid
	}
	if err := verifyTeamContextMirror(receipt); err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	var envelope dto.TeamContextEnvelope
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.SchemaVersion != 1 || config.TeamID != run.TeamID || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision || config.TemplateRevision != snapshot.TemplateRevision || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil || spec.RoleKey != task.RoleKey || envelope.CapabilitiesDigest != run.CapabilitiesDigest || envelope.WorkspaceID != run.WorkspaceID || envelope.ClientInstanceID != run.ClientInstanceID {
		return nil, invalid
	}
	if err := validateTeamDecompositionPrepareTask(spec, config); err != nil {
		return nil, err
	}
	if err := validateTeamCommandAcceptancePlan(spec, envelope); err != nil {
		return nil, err
	}
	if input.ExecutionLifetime != nil {
		if err := validateTeamRoleLifetimeCapability(envelope, run.CapabilitiesDigest); err != nil {
			return nil, err
		}
		if err := validateTeamRoleLifetime(TeamRoleBundle{Deadline: input.Deadline, ExecutionLifetime: input.ExecutionLifetime}); err != nil {
			return nil, err
		}
	}
	var role model.TeamExecutionRole
	if err := validateTeamVisualExecutionRefs(spec.VisualDesignRefs, config.TemplateKey); err != nil {
		return nil, err
	}
	roles := []string{}
	for _, candidate := range config.Roles {
		roles = append(roles, candidate.RoleKey)
		if candidate.RoleKey == task.RoleKey {
			role = candidate
		}
	}
	if role.RoleKey == "" || role.EffectiveModel != task.Model || role.ReasoningEffort != task.ReasoningEffort {
		return nil, invalid
	}
	contract, err := GetTeamRoleContract(role.RoleKey, role.ContractVersion)
	if err != nil {
		return nil, err
	}
	if original != nil {
		if _, err := teamFeatureDeliveryGuidance(original.Contract.FeatureDeliveryPolicy); err != nil {
			return nil, err
		}
		contract.FeatureDeliveryPolicy = original.Contract.FeatureDeliveryPolicy
	}
	if original != nil && role.RoleKey == model.TeamRoleAssistant {
		if _, err := teamProjectMemoryRetentionGuidance(original.Contract.MemoryRetentionPolicy); err != nil {
			return nil, err
		}
		contract.MemoryRetentionPolicy = original.Contract.MemoryRetentionPolicy
		if _, err := teamAssistantFrozenProgressInstruction(original.Contract); err != nil {
			return nil, err
		}
		// A policy addition must not turn a replay of unchanged task inputs into
		// a different bundle and thereby reset or reject existing progress.
		contract.ProgressPolicyVersion = original.Contract.ProgressPolicyVersion
		contract.ProgressRules = append([]string(nil), original.Contract.ProgressRules...)
	}
	contract.Outputs = append(contract.Outputs, teamVisualDesignDraftRoleOutputs(spec)...)
	if spec.Purpose == teamAssistantSideTask {
		if run.WorkstreamKind != "intake" || run.ParentRunID == "" || role.RoleKey != model.TeamRoleAssistant {
			return nil, invalid
		}
		contract.Responsibilities = []string{"直接完成当前用户的旁路需求，必要时自行使用已授权工具获取资料；保留主线目标。"}
		contract.Admission = nil
		contract.Outputs = []string{"实际答复或工具成果、必要的验证证据以及仍未完成的事项。"}
		contract.Acceptance = []string{"只完成当前旁路请求；不用新建项目、DAG、设计文档、多岗位交接或专家。"}
		contract.ExitConditions = []string{"已完成才返回 delivered；缺少不可自行取得的资料才询问，未完成事项仍由助手负责。"}
	}
	if spec.Purpose == teamInitialDecomposition {
		contract.Responsibilities = append(contract.Responsibilities, "完成一次只读的项目复杂度首拆，形成可校验的任务蓝图候选；不得直接实施下游任务。")
		contract.Outputs = append(contract.Outputs, "decomposition_baseline 候选：端/模块边界、任务 DAG、负责人、接口/验收、写范围、风险和预算")
		contract.Acceptance = append(contract.Acceptance, "候选蓝图有稳定 ID/revision/digest、无依赖环、每项任务有唯一执行/验收负责人，并返回 assistant 接续")
	}
	if spec.Purpose == teamGoalPatrolTask {
		if task.RoleKey != model.TeamRoleTechnicalExpert || input.ActivityKind != "discovery" || len(spec.AllowedTools) != 0 || len(spec.WritePaths) != 0 || len(spec.Dependencies) != 0 || spec.MaxModelSteps != 1 {
			return nil, invalid
		}
		contract.Responsibilities = []string{"只读评估原始/当前远中近期目标、完整业务/技术设计、项目约束与最近一小时工作；检查拆分、调度、主线漂移及质量/成本，优先质量和成本。", "无论工作好坏都给评价；建议由 assistant 接续，不接管编码，不改变原目标。"}
		contract.Admission = []TeamRoleInputRequirement{{"escalation_evidence", []string{"discovery"}}}
		contract.Outputs = []string{`返回完整 role-result/v1；decisions 必须恰一条严格 JSON 字符串，字段仅 schema:"team-goal-patrol-evaluation/v1", report_id, input_digest, quality, findings, next_actions, evidence_refs。report_id/input_digest 从完整 escalation_evidence 输入取得；quality 仅 good/needs_attention/blocked。Summary 写评价摘要；不得把子 JSON 单独当外层回复。`, `Evidence 至少引用已收到的完整输入，Source="context_receipt", Version=该输入的 digest, ActualResultRef=该输入的 source；不得虚构工具证据。NextRecipient 固定 assistant。`}
		contract.ToolPolicy, contract.WritePolicy = "no_tools", "no_workspace_writes"
		for _, source := range input.Inputs {
			if source.Key != "escalation_evidence" {
				continue
			}
			var version struct {
				Schema string `json:"schema"`
			}
			if common.Unmarshal([]byte(source.Body), &version) != nil {
				return nil, invalid
			}
			if version.Schema == "" {
				continue
			} // Historical structural patrol audit.
			var frozen teamPatrolCompleteInput
			if common.DecodeJsonStrict([]byte(source.Body), &frozen) != nil || validateTeamPatrolFrozenRequirements(frozen) != nil {
				return nil, invalid
			}
			memoryInstruction, err := teamProjectMemoryPatrolInstruction(frozen)
			if err != nil {
				return nil, err
			}
			if memoryInstruction != "" {
				contract.Responsibilities = append(contract.Responsibilities, memoryInstruction)
			}
			retentionInstruction, err := teamProjectMemoryRetentionGuidance(frozen.ProjectMemoryRetentionPolicy)
			if err != nil {
				return nil, err
			}
			if retentionInstruction != "" {
				contract.Responsibilities = append(contract.Responsibilities, retentionInstruction)
			}
			if frozen.RegressionReviewPolicy != "" {
				instruction := teamRegressionReviewInstruction
				if frozen.RegressionReviewPolicy == teamRegressionReviewPolicyV1 {
					instruction = teamRegressionReviewInstructionV1
				} else if frozen.RegressionReviewPolicy != teamRegressionReviewPolicyVersion {
					return nil, invalid
				}
				contract.ProgressPolicyVersion = frozen.RegressionReviewPolicy
				contract.ProgressRules = []string{instruction}
				contract.Responsibilities = append(contract.Responsibilities, instruction)
			}
			if frozen.LoopReview != nil {
				contract.Outputs = append(contract.Outputs, teamLoopExpertInstruction)
				if frozen.LoopReview.ExpertFollowupPolicy == teamLoopExpertFollowupPolicy {
					contract.Outputs = append(contract.Outputs, teamLoopExpertFollowupInstruction)
				}
			}
			if frozen.RoleContextPolicy == teamProjectRoleContextPolicy {
				contract.Responsibilities = append(contract.Responsibilities, teamProjectRoleContextInstruction)
			}
			if frozen.Schema == teamPatrolInputV2 {
				if frozen.TaskResultReviewPolicy == teamTaskResultReviewPolicy {
					contract.Outputs = append(contract.Outputs, teamTaskResultReviewInstruction)
				}
				contract.Responsibilities = append(contract.Responsibilities, "Read every original user requirement in requirements, including completed, pending, failed, withdrawn and unresolved carry-over entries. Evaluate the assistant's actual classification, dispatch and application evidence item by item; do not replace the user's goal.")
				contract.Outputs[0] = `Return a complete role-result/v1. Its single decisions JSON must have schema:"team-goal-patrol-evaluation/v2", report_id, input_digest, quality, findings, next_actions, evidence_refs, requirements_digest, requirement_reviews. Copy the frozen requirements_digest. Each requirement_reviews entry must contain requirement_id, input_sha256, handling_digest, assistant_judgment (correct/missed/misclassified/misdispatched/pending/insufficient_evidence), resolution (resolved/pending/failed/withdrawn/unknown), reason and evidence_refs chosen from that requirement, plus correction_owner:"assistant" and a concrete correction_action for each non-correct, failed or unknown item. Review EVERY requirement exactly once, preserving its ID and digests, even if failed, canceled or pending. Missing original evidence requires insufficient_evidence+unknown and non-good quality. A justified pending task with a recorded responsible next action may be correctly handled; it remains pending. Overall good requires every assistant judgment correct and every item resolved/withdrawn or justified pending. Do not invent an original cancellation message, tool result or approval.`
			}
		}
		contract.Acceptance = []string{"评价结论引用实际冻结输入；明确好处、风险、漂移和下一动作。评价落盘不是项目完成，也不解除未决工具/模型状态。"}
	}
	if len(input.AcceptanceIDs) == 0 || strings.TrimSpace(input.NextAction) == "" {
		return nil, invalid
	}
	for _, id := range input.AcceptanceIDs {
		if !validTeamIdentifier(id) {
			return nil, invalid
		}
	}
	if role.RoleKey == model.TeamRoleAssistant && input.ActivityKind == "implementation" {
		if input.AssistantSubstitutionReason != "user_requested" && input.AssistantSubstitutionReason != "primary_unavailable" && input.AssistantSubstitutionReason != "bounded_assist" || input.AssistantSubstitutionEvidence == "" {
			return nil, teamProtocolError("team_assistant_substitution_denied", 409, "assistant coding requires a bounded recorded substitution")
		}
	}
	var capabilities struct {
		Tools []string `json:"tools"`
	}
	if common.Unmarshal(envelope.ToolsCapabilities, &capabilities) != nil {
		return nil, invalid
	}
	for _, tool := range spec.AllowedTools {
		if !teamStringContains(capabilities.Tools, tool) {
			return nil, invalid
		}
		if tool == teamRuntimePageCaptureTool && (config.TemplateKey != model.TeamTemplateHeavy || role.RoleKey != model.TeamRoleLeadArt && role.RoleKey != model.TeamRoleRegressionTesting || !hasTeamRuntimePageCaptureCapability(envelope.ToolsCapabilities)) {
			return nil, teamRuntimePageCaptureError("capability_missing")
		}
	}
	for _, writePath := range spec.WritePaths {
		if writePath == "" || path.IsAbs(writePath) || path.Clean(writePath) != writePath || writePath == ".." || strings.HasPrefix(writePath, "../") || strings.ContainsAny(writePath, "\\:\x00") {
			return nil, invalid
		}
	}
	// Image roles use the image protocol, never general terminal or Chat tools.
	if role.RoleKey == model.TeamRoleArt && len(spec.AllowedTools) != 0 {
		return nil, teamProtocolError("team_role_tool_denied", 409, "image role cannot receive general execution tools")
	}
	remainingSteps := min(run.MaxModelSteps-run.StartedModelSteps, task.MaxModelSteps-task.StartedModelSteps)
	remainingQuota := run.MaxCostQuota - run.SettledQuota - run.ReservedQuota
	if teamStringContains(spec.AllowedTools, teamDecompositionPrepareTool) && remainingSteps < 2 {
		return nil, teamDecompositionPrepareInvalid()
	}
	if remainingSteps < 0 || remainingQuota < 0 {
		return nil, invalid
	}
	responsibility := TeamRoleResponsibility{CoordinatorRole: model.TeamRoleAssistant, ExecutionOwner: role.RoleKey, AcceptanceOwner: model.TeamRoleRegressionTesting, NextAction: input.NextAction}
	if design, err := teamDesignDocumentTask(config, envelope, spec); err != nil {
		return nil, err
	} else if design {
		if task.AcceptanceOwner != model.TeamRoleMainProgram {
			return nil, teamDesignInvalid()
		}
		responsibility.AcceptanceOwner = model.TeamRoleMainProgram
	}
	if role.RoleKey == model.TeamRoleRegressionTesting {
		responsibility.AcceptanceOwner = model.TeamRoleAssistant
	}
	if spec.Purpose == teamAssistantSideTask || spec.Purpose == teamGoalPatrolTask {
		responsibility.AcceptanceOwner = model.TeamRoleAssistant
	}
	bundle := &TeamRoleBundle{SchemaVersion: 1, PolicyVersion: model.TeamRoleContractVersion, OutputContractVersion: "role-result/v1", RunID: run.ID, TaskID: task.ID, ProjectID: run.ProjectID, InputSnapshotID: receipt.ID, InputDigest: receipt.Digest, WorkspaceEpoch: run.WorkspaceEpoch, ActivityKind: input.ActivityKind, Purpose: spec.Purpose, RoleSnapshot: role, Contract: contract, Goal: spec.Goal, AcceptanceIDs: input.AcceptanceIDs, AcceptanceCriteria: spec.AcceptanceCriteria, CommandAcceptanceRules: spec.CommandAcceptanceRules, Constraints: envelope.Constraints, Objectives: envelope.Objectives, Inputs: input.Inputs, Handoff: envelope.Handoff, AllowedTools: spec.AllowedTools, WritePaths: spec.WritePaths, PendingOperations: input.PendingOperations, RemainingModelSteps: remainingSteps, RemainingQuota: remainingQuota, QuoteRef: input.QuoteRef, Deadline: input.Deadline, Responsibility: responsibility, Ready: true, Gaps: []TeamRegisteredGap{}, AvailableRoles: roles}
	bundle.VisualDesignRefs = spec.VisualDesignRefs
	bundle.ReviewTargets = input.ReviewTargets
	inputByKey := map[string]TeamRoleInput{}
	for _, item := range input.Inputs {
		if item.Key == "" || item.Source == "" || item.Version == "" {
			return nil, invalid
		}
		if _, exists := inputByKey[item.Key]; exists {
			return nil, invalid
		}
		if item.State == "loaded" {
			if TeamBytesDigest([]byte(item.Body)) != item.Digest {
				return nil, invalid
			}
		} else if item.State != "not_loaded" && item.State != "missing" && item.State != "conflicting" && item.State != "stale" {
			return nil, invalid
		}
		inputByKey[item.Key] = item
	}
	// The assistant is the coordinator and must be able to accept an assignment
	// even when the project snapshot is incomplete.  Missing context is recorded
	// as an owned gap below, so it cannot disappear into an unowned gray area;
	// it is not a reason to refuse the assignment.  Other roles retain the
	// existing hard admission gate and wait for their required inputs.
	softAdmission := role.RoleKey == model.TeamRoleAssistant
	for _, requirement := range contract.Admission {
		if !teamStringContains(requirement.RequiredFor, input.ActivityKind) {
			continue
		}
		item, found := inputByKey[requirement.Key]
		if found && item.State == "loaded" {
			continue
		}
		if !softAdmission {
			bundle.Ready = false
		}
		bundle.Gaps = append(bundle.Gaps, TeamRegisteredGap{GapKey: "input:" + requirement.Key, Kind: "input_missing", MissingItem: requirement.Key, Impact: "required for " + input.ActivityKind, AffectedTaskID: task.ID, AffectedAcceptanceIDs: input.AcceptanceIDs, ResolutionOwner: role.RoleKey, Coordinator: model.TeamRoleAssistant, NextAction: "read or obtain the actual versioned input", ResumeCondition: "input body loaded with a verified digest", State: "open"})
	}
	for _, constraint := range envelope.Constraints {
		if constraint.State != "loaded" {
			if !softAdmission {
				bundle.Ready = false
			}
			bundle.Gaps = append(bundle.Gaps, TeamRegisteredGap{GapKey: "constraint:" + constraint.Path, Kind: "input_missing", MissingItem: constraint.Path, Impact: "project constraints are not loaded", AffectedTaskID: task.ID, ResolutionOwner: role.RoleKey, Coordinator: model.TeamRoleAssistant, NextAction: "read the applicable project constraints", ResumeCondition: "actual constraint body and digest available", State: "open"})
		}
	}
	// Zero remaining money may still admit a truly free model; every actual
	// step is priced and budget checked before send. Step budget is never free.
	if remainingSteps == 0 || input.QuoteRef == "" || input.Deadline <= 0 || (!softAdmission && len(input.PendingOperations) > 0) {
		bundle.Ready = false
		bundle.Gaps = append(bundle.Gaps, TeamRegisteredGap{GapKey: "execution_readiness", Kind: "capability", MissingItem: "available budget, quote, deadline and reconciled operations", Impact: "new execution cannot start", AffectedTaskID: task.ID, ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: "reconcile the recorded operations and execution limits", ResumeCondition: "confirmed available budget and no unresolved operation", State: "open"})
	}
	// Pending tool/model operations are deliberately visible to the assistant,
	// but do not make the coordinator refuse the assignment.  The relay still
	// enforces the single active model-step and all grant/budget checks before a
	// paid send, so this is an ownership handoff rather than a concurrency
	// bypass.
	if softAdmission && len(input.PendingOperations) > 0 {
		bundle.Gaps = append(bundle.Gaps, TeamRegisteredGap{GapKey: "execution_operations", Kind: "execution_unknown", MissingItem: "reconciled in-flight operations", Impact: "existing work needs reconciliation before new side effects", AffectedTaskID: task.ID, ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: "inspect and reconcile each recorded operation before issuing new side effects", ResumeCondition: "all operation states are terminal and journaled", State: "open"})
	}
	bundle.ExecutionLifetime = input.ExecutionLifetime
	// Freeze the server's format guidance with the same inputs and digest that
	// authorize execution. Existing stored bundles remain unchanged.
	if original != nil {
		bundle.RoleResultJSONSchema = original.RoleResultJSONSchema
	} else {
		bundle.RoleResultJSONSchema = teamRoleResultJSONSchema(*bundle)
	}
	body, err := common.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	if len(body) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_role_bundle_too_large", 413, "role execution inputs exceed the byte budget")
	}
	bundle.Digest, err = TeamJSONDigest(body)
	return bundle, err
}

func teamStringContains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func validateInitialDecompositionBaseline(bundle TeamRoleBundle, candidate *dto.TeamDecompositionBaseline) error {
	invalid := teamProtocolError("team_decomposition_baseline_invalid", 422, "initial decomposition result is not a valid blueprint candidate")
	if candidate == nil || candidate.SchemaVersion != 1 || candidate.State != "candidate" || candidate.ProjectID != bundle.ProjectID ||
		candidate.Revision < 1 || !validTeamIdentifier(candidate.BlueprintID) || !teamSHA256Digest(candidate.Digest) || strings.TrimSpace(candidate.BudgetEstimate) == "" || strings.TrimSpace(candidate.NextAction) == "" ||
		len(candidate.Boundaries) == 0 || len(candidate.Tasks) == 0 {
		return invalid
	}
	if candidate.ScopeDigest != "" && !validTeamIdentifier(candidate.ScopeDigest) {
		return invalid
	}
	copyCandidate := *candidate
	copyCandidate.Digest = ""
	body, err := common.Marshal(copyCandidate)
	if err != nil {
		return invalid
	}
	digest, err := TeamJSONDigest(body)
	if err != nil || digest != candidate.Digest {
		return invalid
	}
	roles := map[string]bool{}
	for _, role := range bundle.AvailableRoles {
		roles[role] = true
	}
	boundaryIDs := map[string]bool{}
	for _, boundary := range candidate.Boundaries {
		if !validTeamIdentifier(boundary.BoundaryID) || boundaryIDs[boundary.BoundaryID] || !complexityTextValid(boundary.Name) || !complexityTextValid(boundary.Scope) || len(boundary.Surfaces) == 0 {
			return invalid
		}
		boundaryIDs[boundary.BoundaryID] = true
		for _, surface := range boundary.Surfaces {
			if !complexityTextValid(surface) {
				return invalid
			}
		}
	}
	tasks := map[string]dto.TeamDecompositionTask{}
	acceptanceIDs := map[string]bool{}
	for _, task := range candidate.Tasks {
		_, duplicateTask := tasks[task.TaskID]
		if !validTeamIdentifier(task.TaskID) || duplicateTask || !complexityTextValid(task.Goal) || !roles[task.ExecutionOwner] || !roles[task.AcceptanceOwner] ||
			!complexityTextValid(task.InterfaceContract) || !complexityTextValid(task.NextAction) || len(task.InputRefs) == 0 || len(task.OutputRefs) == 0 || len(task.AcceptanceIDs) == 0 {
			return invalid
		}
		for _, ref := range append(append([]string{}, task.InputRefs...), task.OutputRefs...) {
			if strings.TrimSpace(ref) == "" || len(ref) > 1024 {
				return invalid
			}
		}
		for _, id := range task.AcceptanceIDs {
			if !validTeamIdentifier(id) || acceptanceIDs[id] {
				return invalid
			}
			acceptanceIDs[id] = true
		}
		for _, writePath := range task.WriteScope {
			if writePath == "" || path.IsAbs(writePath) || path.Clean(writePath) != writePath || writePath == ".." || strings.HasPrefix(writePath, "../") || strings.ContainsAny(writePath, "\\:\x00") {
				return invalid
			}
		}
		tasks[task.TaskID] = task
	}
	for _, task := range candidate.Tasks {
		seen := map[string]bool{}
		for _, dependency := range task.Dependencies {
			if dependency == task.TaskID || seen[dependency] || tasks[dependency].TaskID == "" {
				return invalid
			}
			seen[dependency] = true
		}
	}
	visiting, visited := map[string]bool{}, map[string]bool{}
	var visit func(string) bool
	visit = func(id string) bool {
		if visiting[id] {
			return false
		}
		if visited[id] {
			return true
		}
		visiting[id] = true
		for _, dependency := range tasks[id].Dependencies {
			if !visit(dependency) {
				return false
			}
		}
		delete(visiting, id)
		visited[id] = true
		return true
	}
	for id := range tasks {
		if !visit(id) {
			return invalid
		}
	}
	for _, risk := range candidate.Risks {
		if !complexityTextValid(risk.Risk) || !complexityTextValid(risk.Impact) || !roles[risk.Owner] || !complexityTextValid(risk.ResumeCondition) {
			return invalid
		}
	}
	for _, unknown := range candidate.KnownUnknowns {
		if !complexityTextValid(unknown) {
			return invalid
		}
	}
	return nil
}

// Facts are supplied by the trusted artifact/tool journal, not decoded from a
// model's RoleResult. A narrative evidence citation cannot create a tool fact.
type TeamRoleEvidenceFact struct {
	TaskFileVerification       bool            `json:"-"`
	CommandTestVerification    bool            `json:"-"`
	TaskID                     string          `json:"task_id"`
	InputSnapshotID            string          `json:"input_snapshot_id"`
	Ref                        string          `json:"ref"`
	Source                     string          `json:"source"`
	Version                    string          `json:"version"`
	Digest                     string          `json:"digest"`
	Kind                       string          `json:"kind"`         // tool_result or artifact
	State                      string          `json:"state"`        // completed, failed, unknown
	TestOutcome                string          `json:"test_outcome"` // actual result, not completion alone
	AcceptanceIDs              []string        `json:"acceptance_ids"`
	ImageFacts                 json.RawMessage `json:"image_facts,omitempty"`
	ImageVerification          json.RawMessage `json:"image_verification,omitempty"`
	VisualPixelComparison      json.RawMessage `json:"visual_pixel_comparison,omitempty"`
	VisualComposition          json.RawMessage `json:"visual_composition,omitempty"`
	RuntimeCandidateCollection json.RawMessage `json:"runtime_candidate_collection,omitempty"`
	RuntimePageCapture         json.RawMessage `json:"runtime_page_capture,omitempty"`
}

type TeamRoleResultValidation struct {
	DeliveryAccepted bool
	TaskComplete     bool
	ProjectComplete  bool
	Responsibility   TeamRoleResponsibility
	Gaps             []TeamRegisteredGap
	RemainingWork    []TeamRoleResponsibility
	NextRecipient    string
}

func ValidateTeamRoleResult(bundle TeamRoleBundle, result dto.TeamRoleResult, facts []TeamRoleEvidenceFact) (*TeamRoleResultValidation, error) {
	return validateTeamRoleResultForTemplate(bundle, result, facts, "")
}

// The template comes from the run's immutable server snapshot, never a role's
// result or a user's current team settings. No new field is added to bundle wire.
func validateTeamRoleResultForTemplate(bundle TeamRoleBundle, result dto.TeamRoleResult, facts []TeamRoleEvidenceFact, templateKey string) (*TeamRoleResultValidation, error) {
	invalid := teamProtocolError("team_role_result_invalid", 422, "role result lacks matching identity, evidence or recovery responsibility")
	digest := bundle.Digest
	bundle.Digest = ""
	body, err := common.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	computed, err := TeamJSONDigest(body)
	if err != nil || digest == "" || computed != digest {
		return nil, invalid
	}
	if result.SchemaVersion != 1 || result.TaskID != bundle.TaskID || result.RoleKey != bundle.RoleSnapshot.RoleKey || result.ContractVersion != bundle.Contract.ContractVersion || result.InputSnapshotID != bundle.InputSnapshotID || result.ActivityKind != bundle.ActivityKind || strings.TrimSpace(result.Summary) == "" {
		return nil, invalid
	}
	if bundle.Purpose == teamDesignDocumentPurpose && len(result.TestResults) != 0 {
		// Match document ACK admission before creating an uncommittable candidate.
		return nil, teamDesignInvalid()
	}
	if bundle.Purpose == teamInitialDecomposition {
		if result.NextRecipient != model.TeamRoleAssistant {
			return nil, invalid
		}
		if result.Outcome == "delivered" {
			if err := validateInitialDecompositionBaseline(bundle, result.DecompositionBaseline); err != nil {
				return nil, err
			}
		} else if result.DecompositionBaseline != nil {
			return nil, invalid
		}
	} else if result.DecompositionBaseline != nil {
		return nil, invalid
	}
	if !teamStringContains([]string{"delivered", "needs_input", "needs_decision", "needs_capability", "failed"}, result.Outcome) {
		return nil, invalid
	}
	if len(result.Deliverables)+len(result.Evidence)+len(result.Gaps)+len(result.TestResults)+len(result.RemainingWork) > 256 {
		return nil, invalid
	}
	trusted := map[string]TeamRoleEvidenceFact{}
	for _, fact := range facts {
		if fact.Ref == "" || fact.TaskID != bundle.TaskID || fact.InputSnapshotID != bundle.InputSnapshotID {
			return nil, invalid
		}
		if _, exists := trusted[fact.Ref]; exists {
			return nil, invalid
		}
		trusted[fact.Ref] = fact
	}
	evidence := map[string]bool{}
	for _, ref := range result.Evidence {
		fact, ok := trusted[ref.ActualResultRef]
		if !ok || ref.Source != fact.Source || ref.Version != fact.Version || ref.Source == "" || ref.Version == "" {
			return nil, invalid
		}
		evidence[ref.ActualResultRef] = true
	}
	for _, artifact := range result.Deliverables {
		fact, ok := trusted[artifact.ArtifactRef]
		if !ok || fact.Kind != "artifact" || fact.State != "completed" || fact.Digest == "" || fact.Digest != artifact.Digest || artifact.Status != "draft" && artifact.Status != "final" || len(artifact.AcceptanceIDs) == 0 {
			return nil, invalid
		}
		for _, id := range artifact.AcceptanceIDs {
			if !teamStringContains(bundle.AcceptanceIDs, id) {
				return nil, invalid
			}
		}
	}
	if err := validateTeamAssetManifest(bundle, result, trusted, evidence); err != nil {
		return nil, err
	}
	tested := map[string]bool{}
	for _, test := range result.TestResults {
		if !teamStringContains(bundle.AcceptanceIDs, test.AcceptanceID) || tested[test.AcceptanceID] || !teamStringContains([]string{"pass", "fail", "not_run", "blocked", "inconclusive"}, test.Status) {
			return nil, invalid
		}
		tested[test.AcceptanceID] = true
		if test.Status == "pass" || test.Status == "fail" {
			fact, ok := trusted[test.EvidenceRef]
			if !ok || !evidence[test.EvidenceRef] || fact.Kind != "tool_result" || fact.State != "completed" && fact.State != "failed" || fact.TestOutcome != test.Status || test.Status == "pass" && fact.State != "completed" || !teamStringContains(fact.AcceptanceIDs, test.AcceptanceID) {
				return nil, teamProtocolError("team_role_evidence_required", 422, "test status requires the matching actual tool result")
			}
		} else if strings.TrimSpace(test.Reason) == "" {
			return nil, invalid
		}
	}
	config := model.TeamExecutionConfig{TemplateKey: templateKey}
	for _, key := range bundle.AvailableRoles {
		config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: key})
	}
	validated := &TeamRoleResultValidation{DeliveryAccepted: true, Responsibility: bundle.Responsibility, Gaps: []TeamRegisteredGap{}, RemainingWork: []TeamRoleResponsibility{}, NextRecipient: result.NextRecipient}
	if validated.NextRecipient == "" {
		validated.NextRecipient = model.TeamRoleAssistant
	}
	if !teamStringContains(bundle.AvailableRoles, validated.NextRecipient) {
		return nil, invalid
	}
	gapKeys := map[string]bool{}
	for _, gap := range result.Gaps {
		if !validTeamIdentifier(gap.GapKey) || gapKeys[gap.GapKey] || strings.TrimSpace(gap.MissingItem) == "" || strings.TrimSpace(gap.Impact) == "" || strings.TrimSpace(gap.ResumeCondition) == "" {
			return nil, invalid
		}
		gapKeys[gap.GapKey] = true
		for _, ref := range gap.Evidence {
			if !evidence[ref] {
				return nil, invalid
			}
		}
		for _, id := range gap.AffectedAcceptanceIDs {
			if !teamStringContains(bundle.AcceptanceIDs, id) {
				return nil, invalid
			}
		}
		responsibility, err := ResolveTeamResponsibility(config, gap.Kind, gap.NextAction)
		if err != nil {
			return nil, err
		}
		validated.Gaps = append(validated.Gaps, TeamRegisteredGap{GapKey: gap.GapKey, Kind: gap.Kind, MissingItem: gap.MissingItem, Impact: gap.Impact, Evidence: gap.Evidence, AffectedTaskID: bundle.TaskID, AffectedAcceptanceIDs: gap.AffectedAcceptanceIDs, ResolutionOwner: responsibility.ExecutionOwner, Coordinator: model.TeamRoleAssistant, NextAction: gap.NextAction, ResumeCondition: gap.ResumeCondition, State: "open"})
	}
	for _, work := range result.RemainingWork {
		if strings.TrimSpace(work.Description) == "" {
			return nil, invalid
		}
		responsibility, err := ResolveTeamResponsibility(config, work.ResponsibilityKind, work.NextAction)
		if err != nil {
			return nil, err
		}
		validated.RemainingWork = append(validated.RemainingWork, responsibility)
	}
	if result.Outcome != "delivered" && len(validated.Gaps)+len(validated.RemainingWork) == 0 {
		return nil, invalid
	}
	if result.Outcome == "delivered" && len(result.Deliverables)+len(result.Evidence)+len(result.TestResults) == 0 && bundle.Purpose != teamAssistantSideTask {
		return nil, invalid
	}
	if bundle.Purpose == teamAssistantSideTask && validated.NextRecipient != model.TeamRoleAssistant {
		return nil, invalid
	}
	if bundle.Purpose == teamAssistantSideTask {
		for i := range validated.Gaps {
			validated.Gaps[i].ResolutionOwner = model.TeamRoleAssistant
		}
		for i := range validated.RemainingWork {
			validated.RemainingWork[i].ExecutionOwner, validated.RemainingWork[i].AcceptanceOwner = model.TeamRoleAssistant, model.TeamRoleAssistant
			validated.RemainingWork[i].ActingFor = ""
		}
	}
	// Delivery is merely a validated report; owner transfers and completion need
	// durable acceptance/ACK and all project gates, outside this pure validator.
	return validated, nil
}

// DecodeRoleResult rejects owner/state injection and unknown result fields.
func DecodeTeamRoleResult(raw []byte) (dto.TeamRoleResult, error) {
	var result dto.TeamRoleResult
	if len(raw) > dto.TeamContextByteBudget || common.DecodeJsonStrict(raw, &result) != nil {
		return result, teamProtocolError("team_role_result_invalid", 422, "invalid role result document")
	}
	return result, nil
}
