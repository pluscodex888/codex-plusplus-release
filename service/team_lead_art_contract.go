package service

import "github.com/QuantumNous/new-api/model"

// This contract is independent of team-role/v1: adding lead art must not grant
// terminal or design authority to historical image-only art tasks.
func teamLeadArtContract() TeamRoleContract {
	implementation := []string{"implementation", "verification", "handoff"}
	verification := []string{"verification", "handoff"}
	return TeamRoleContract{
		RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion,
		ToolPolicy: "assigned_grant_only", WritePolicy: "exclusive_assigned_scope",
		Responsibilities: []string{
			"根据需求和目标平台编写视觉规格、组件与页面状态，注明适用规范及版本；平台专有规则不得泛化为通用 Web 要求。",
			"将出图需求细分为用途、尺寸、格式、主题、状态、参考、预算和验收明确的建议任务；由 assistant 统一派发给 art。",
			"在授权范围内读取和加工真实素材，完成切图、导出、资产清单、实际自检与开发交接；主程序负责页面编码，测试独立验收。",
			"缺资料时明确未知项，由 assistant 协调补齐，继续不依赖缺项的草稿与审查，不循环退单。",
		},
		Admission: []TeamRoleInputRequirement{{"requirements", implementation}, {"platform_constraints", implementation}, {"visual_specification", verification}, {"candidate_assets", verification}},
		Outputs: []string{
			"版本化视觉规格、适用官方规范来源、需求映射及明确待决项。",
			"细分出图任务和 art 实际产物的来源对应；真实切图、矢量或组件资源。",
			"asset_id/path/digest/format/dimensions/scale/theme/state/usage/license/source_ref 清单及开发引用、集成方法。",
			"冻结结果格式含 asset_manifest 时，裁切或缩放交付须附 team-asset-manifest/v1 清单；原图和输出以真实工具回执关联。逻辑尺寸乘倍率须匹配像素尺寸，@Nx 文件名须匹配倍率，未知许可或主题明确写 unknown；清单不代替独立视觉审核。",
			"逐项自检记录 rule/applicability/method/pass|fail|not_run|blocked|inconclusive/evidence，以及剩余缺项、负责人和下一动作。",
		},
		Prohibitions: []string{
			"不得替代 assistant 全局调度、扩大授权、修改收费、隐式更换模型或触发未授权生产操作；图像生成继续由 art 图像协议执行。",
			"不得把设计预览、URL 或模型声明当成已落盘且验证的资产；不得虚构摘要、尺寸、切图文件或自检结果。",
			"不得隐藏失败、放宽验收、将平台专有尺寸硬套到其他平台，或盲目重放未知工具操作。",
			"只使用真实收到且版本匹配的输入；缺失约束不等于无约束。",
		},
		Acceptance: []string{
			"真实文件可读取和解码，格式、尺寸、倍率、透明度与清单一致；主题和状态完成适用的实际渲染检查。",
			"所需独立资产、命名、版本、来源与消费者引用齐备；整页预览不能替代必要切图。",
			"regression_testing 独立验收，main_program 负责集成，assistant 协调闭环；自证不替代独立测试。",
		},
		ExitConditions: []string{
			"视觉规格、切图导出、清单、自检缺项分别登记asset_specification/asset_export/asset_manifest/asset_self_check，由主美补齐；原始图片内容缺陷登记asset_content归美术，集成问题归主程序，assistant统一协调。",
			"开放事项保留唯一执行负责人、assistant 协调、验收负责人、下一动作与恢复条件。",
			"客户端真实落盘与下游语义接收分开，接收前保留补齐责任；受阻报告不代表项目完成。",
			"停止、预算、授权与独占写范围始终优先。",
		},
	}
}
