/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import i18n from '@/i18n/config'

export const evaluationNamespace = 'team-evaluation'
const zh: Record<string, string> = {
  'Evaluation scores': '评测评分',
  'Evaluation summary': '评测汇总',
  'Scores and complete evidence do not constitute business acceptance.':
    '评分及证据齐全不等于业务验收通过。',
  'Composite score': '综合分',
  'Quality score': '质量分',
  'Frozen weights (quality / cost / time)': '冻结权重（质量 / 费用 / 时间）',
  'Recorded quota': '已记录费用（额度单位）',
  'Recorded relay duration (ms)': '已记录中转耗时（毫秒）',
  'Steps with duration / total': '有耗时记录的步骤 / 总步骤',
  'Frozen cost target (quota)': '冻结费用目标（额度单位）',
  'Frozen relay duration target (ms)': '冻结中转耗时目标（毫秒）',
  'Not frozen': '未冻结',
  'Duration sums recorded relay requests; it is not elapsed wall time. Missing durations are excluded.':
    '耗时为已记录请求的中转耗时之和，不是实际经过时间；不含缺失记录。',
  'Missing evidence': '缺失证据',
  'Role assessments': '岗位评分',
  Score: '评分',
  'Evidence references': '证据引用',
  'Frozen document evidence': '冻结文档证据',
  Document: '文档',
  'Document version': '文档版本',
  'Archive state': '归档状态',
  'Git commit': 'Git 提交',
  'Not archived': '未归档',
  Unavailable: '不可用',
  'Not assessed': '未评',
  incomplete: '资料不完整',
  provisional: '暂定评分',
  evidence_complete_not_business_acceptance: '证据齐全，业务尚未签收',
  quality_review_missing: '缺少质量审核',
  git_archive_pending: 'Git 归档待完成',
  role_assessment_missing: '缺少岗位评分',
  scoring_scale_not_frozen: '未冻结评分尺度',
  run_not_completed: '运行尚未完成',
  budget_changed_or_exceeded: '预算已改变或超出',
  ledger_not_reconciled: '账本尚未对齐',
  relay_duration_incomplete: '中转耗时记录不完整',
  'Read an existing plan and result. An optional review selects that exact assessment. No execution is started.':
    '读取已有评测计划和结果；可指定一份审核，不会启动执行。',
  'Plan ID': '计划编号',
  'Result ID': '结果编号',
  'Review ID (optional)': '审核编号（可选）',
  'Enter valid plan and result IDs (up to 64 characters).':
    '请输入有效的计划和结果编号（最多64个字符）。',
  'Read evaluation': '读取评测',
  'Selected documents': '当前读取的文档',
  'No review selected': '未选择审核',
  'Loading evaluation...': '正在读取评测…',
  'Unable to read this evaluation. Check the selected documents and account.':
    '无法读取评测，请核对所选文档和当前账号。',
  Refresh: '刷新',
}
i18n.addResourceBundle('zh', evaluationNamespace, zh, true, true)
i18n.addResourceBundle(
  'en',
  evaluationNamespace,
  Object.fromEntries(Object.keys(zh).map((key) => [key, key])),
  true,
  true
)
i18n.addResourceBundle(
  'en',
  evaluationNamespace,
  {
    incomplete: 'Incomplete',
    provisional: 'Provisional score',
    evidence_complete_not_business_acceptance:
      'Evidence complete; business acceptance pending',
    quality_review_missing: 'Quality review missing',
    git_archive_pending: 'Git archive pending',
    role_assessment_missing: 'Role assessment missing',
    scoring_scale_not_frozen: 'Scoring scale not frozen',
    run_not_completed: 'Run not completed',
    budget_changed_or_exceeded: 'Budget changed or exceeded',
    ledger_not_reconciled: 'Ledger not reconciled',
    relay_duration_incomplete: 'Relay duration incomplete',
  },
  true,
  true
)
