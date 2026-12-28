import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { AppState, ScrollView, StyleSheet, Text, TextInput, TouchableOpacity, View } from 'react-native';
import * as Crypto from 'expo-crypto';
import type { TeamVisualDecisionRecord, TeamVisualDecisionSummary } from '@codex-mobile/protocol';
import type { TeamVisualDecisionClient, TeamVisualDecisionPreparation, TeamVisualRevokePreparation } from '../terminal-control/team-visual-decision-client';
import type { TeamVisualDecisionRecoveryEntry } from '../terminal-control/team-visual-decision-recovery-journal';
import type { TeamVisualReviewSession } from '../terminal-control/team-visual-review-session';
import type { TeamVisualDecisionDirectoryClient } from '../terminal-control/team-visual-decision-directory-client';

type Props = {
  client?: TeamVisualDecisionClient;
  directory?: TeamVisualDecisionDirectoryClient;
  mode: 'review' | 'recovery';
  review?: TeamVisualReviewSession;
  canApprove?: boolean;
  /** Changes when originals fail; discard preparations but retain sent/unknown
   * command state so a new render cannot unlock another conflicting write. */
  reviewRevision?: number;
  assertSurfaceCurrent(): void;
};
type Prepared = ({ kind: 'decision'; value: TeamVisualDecisionPreparation } | { kind: 'revoke'; value: TeamVisualRevokePreparation }) & { revision: number; assertCurrent(): void };
const decisionNames: Record<string, string> = { approve: '采用', reject: '退回', revoke: '撤回' };
const stateNames: Record<string, string> = { approved: '已采用', rejected: '已退回', revoked: '已撤回' };
const decisionName = (value: string) => decisionNames[value] ?? value;
const stateName = (value: string) => stateNames[value] ?? value;

/** A final write only starts in the final native onPress. Prepared nonces live
 * in this surface, never in persistent UI state; the existing command journal
 * owns command IDs and unknown-result recovery. */
export function TeamVisualDecisionPanel({ client, directory, mode, review, canApprove = false, reviewRevision = 0, assertSurfaceCurrent }: Props) {
  const [busy, setBusy] = useState(false), [prepared, setPrepared] = useState<Prepared | null>(null);
  const [inputText, setInputText] = useState(''), [message, setMessage] = useState('');
  const [rows, setRows] = useState<readonly Readonly<TeamVisualDecisionRecoveryEntry>[]>([]);
  const [history, setHistory] = useState<readonly Readonly<TeamVisualDecisionSummary>[]>([]);
  const [historyCursor, setHistoryCursor] = useState(''), [historyMessage, setHistoryMessage] = useState('');
  const [record, setRecord] = useState<TeamVisualDecisionRecord | null>(null);
  const [selected, setSelected] = useState<readonly string[]>([]);
  const [locked, setLocked] = useState(false), [expired, setExpired] = useState(false);
  const [unknownCommand, setUnknownCommand] = useState<string | null>(null);
  const life = useRef({ mounted: false, failed: false, busy: false, wrote: false, generation: 1 });
  const current = useRef({ client, directory, review, assertSurfaceCurrent, canApprove, reviewRevision });
  current.current = { client, directory, review, assertSurfaceCurrent, canApprove, reviewRevision };
  const preparation = useRef<Prepared | null>(null), text = useRef(inputText);
  if (preparation.current && preparation.current.revision !== reviewRevision) preparation.current = null;
  text.current = inputText;
  const check = () => {
    const state = life.current;
    if (!state.mounted || state.failed || AppState.currentState !== 'active' || current.current.client !== client) throw new Error('操作界面已失效，请关闭后重新打开');
    try { current.current.assertSurfaceCurrent(); if (!client && !directory) throw new Error('记录能力不可用'); client?.assertCurrent(); if (!client) directory?.assertCurrent(); }
    catch (error) { state.failed = true; throw error; }
  };
  const failSurface = () => {
    life.current.failed = true; life.current.generation++;
    preparation.current = null;
    if (life.current.mounted) { setPrepared(null); setExpired(true); setMessage('界面已离开前台，请关闭后重新打开。已发送的操作仅可查回。'); }
  };
  useLayoutEffect(() => {
    life.current.mounted = true;
    return () => { life.current.mounted = false; life.current.failed = true; preparation.current = null; };
  }, [client]);
  useLayoutEffect(() => {
    setPrepared(null);
    // Do not reset life.wrote, locked or unknownCommand on an image failure.
    // The original command must still be reconciled through GET-only lookup.
  }, [reviewRevision]);
  useEffect(() => {
    const change = AppState.addEventListener('change', value => { if (value !== 'active') failSurface(); });
    const blur = AppState.addEventListener('blur', failSurface);
    const watch = setInterval(() => {
      try {
        check(); const ready = preparation.current?.value.ready;
        if (ready && Date.now() >= ready.expiresAtMs) { preparation.current = null; setPrepared(null); setExpired(true); setMessage('确认已过期，请关闭后重新核对。'); }
      } catch { failSurface(); }
    }, 250);
    return () => { change.remove(); blur.remove(); clearInterval(watch); };
  }, [client]);
  const runRead = async (operation: () => Promise<void>) => {
    if (life.current.busy) return;
    try { check(); life.current.busy = true; setBusy(true); await operation(); check(); }
    catch { if (life.current.mounted && !life.current.failed) setMessage('暂时无法核实结果，请稍后查回；不会重发操作。'); }
    finally { life.current.busy = false; if (life.current.mounted) setBusy(false); }
  };
  const list = () => runRead(async () => { if (!client) return; const result = await client.listRecovery(); check(); setRows(result); if (!result.length) setMessage('本机没有待查回的设计操作。'); });
  const listDirectory = (after = '') => runRead(async () => {
    if (!directory || current.current.directory !== directory) return;
    directory.assertCurrent();
    const result = await directory.list(after); check();
    if (current.current.directory !== directory) throw new Error('设计决定目录已变更');
    directory.assertCurrent();
    setHistory(previous => after ? [...previous, ...result.decisions] : result.decisions);
    setHistoryCursor(result.nextDecisionId);
    setHistoryMessage(result.decisions.length || after ? '' : '当前项目还没有已记录的设计决定。');
  });
  useEffect(() => { if (mode === 'recovery') void (async () => { await list(); await listDirectory(); })(); }, [client, directory, mode]);
  const showRecord = (value: TeamVisualDecisionRecord) => {
    preparation.current = null; setPrepared(null);
    setRecord(value); setSelected([]); setMessage(`已核实${decisionName(value.decision)}记录。以下状态为本次查询的当前结果。`);
  };
  const lookup = (commandId: string) => runRead(async () => {
    if (!client) return;
    const result = await client.lookup(commandId); check();
    if (result.outcome === 'recorded') { showRecord(result.record); setUnknownCommand(null); }
    else setMessage('尚未查到原操作结果，仍保持未核实；不会重新发送。');
    const entries = await client.listRecovery(); check(); setRows(entries);
  });
  const selectRecord = (entry: Readonly<TeamVisualDecisionRecoveryEntry>) => runRead(async () => {
    if (!client) return;
    if (entry.status !== 'recorded') { const result = await client.lookup(entry.commandId); check(); if (result.outcome === 'recorded') showRecord(result.record); else setMessage('原操作仍未核实；只可继续查回。'); }
    else { const result = await client.get(entry.decisionId); check(); showRecord(result.record); }
  });
  const selectHistory = (entry: Readonly<TeamVisualDecisionSummary>) => runRead(async () => {
    if (!client || !directory || current.current.directory !== directory) return;
    directory.assertCurrent();
    // Historical summaries never authorize revocation. Read the full current
    // projection through the original decision client before offering states.
    const result = await client.get(entry.decision_id); check();
    if (current.current.directory !== directory) throw new Error('设计决定目录已变更');
    directory.assertCurrent(); showRecord(result.record);
  });
  const prepare = (decision: 'approve' | 'reject') => runRead(async () => {
    if (!client || life.current.wrote || expired || !review || (decision === 'approve' && !current.current.canApprove)) return;
    preparation.current = null; setPrepared(null);
    const revision = current.current.reviewRevision;
    const checkPreparation = () => { check();
      if (current.current.reviewRevision !== revision) throw new Error('原图状态已变化，请重新核对决定'); };
    const captured = review.captureDecisionReview(decision, checkPreparation);
    const value = await client.prepareDecision(captured, decision); checkPreparation();
    const next: Prepared = { kind: 'decision', value, revision,
      assertCurrent: () => { checkPreparation(); captured.assertCurrent(); } };
    preparation.current = next; setPrepared(next); setMessage('请核对下列范围，再点击最终确认。');
  });
  const prepareRevoke = () => runRead(async () => {
    if (!client || life.current.wrote || expired || !record || record.decision !== 'approve' || !selected.length) return;
    preparation.current = null; setPrepared(null);
    const value = await client.prepareRevoke(record.decision_id, selected, check); check();
    const next: Prepared = { kind: 'revoke', value, revision: current.current.reviewRevision, assertCurrent: check }; preparation.current = next; setPrepared(next); setMessage('仅撤回下列选中状态，请核对后确认。');
  });
  const commit = async (expected: Prepared | null) => {
    const captured = preparation.current;
    if (!client || !captured || captured !== expected || captured.revision !== current.current.reviewRevision || life.current.busy || life.current.wrote || !text.current.trim()) return;
    try {
      check(); captured.assertCurrent();
      if (Date.now() >= captured.value.ready.expiresAtMs || captured.kind === 'decision' && captured.value.ready.decision === 'approve' && !current.current.canApprove) throw new Error('确认已失效');
      // The UI event/time is captured synchronously in this actual onPress,
      // before any asynchronous journal or network work, never during prepare.
      const tap = { eventId: Crypto.randomUUID(), inputText: text.current, tapAtMs: Date.now(), foregroundGeneration: life.current.generation };
      life.current.wrote = true; life.current.busy = true; preparation.current = null;
      setLocked(true); setBusy(true); setPrepared(null); setMessage('正在核实决定结果…');
      const result = captured.kind === 'decision' ? await client.decide(captured.value, tap) : await client.revoke(captured.value, tap);
      check(); showRecord(result.record);
    } catch (error) {
      if (life.current.mounted && !life.current.failed) {
        const commandId = (error as { commandId?: string } | null)?.commandId;
        if (commandId) setUnknownCommand(commandId);
        setMessage(life.current.wrote ? '本次结果尚未核实。请查询原操作，不要重复提交。' : '确认已失效，请关闭后重新核对。');
      }
    } finally { life.current.busy = false; if (life.current.mounted) setBusy(false); }
  };
  const ready = prepared?.value.ready;
  const selectedStates = ready?.stateIds ?? [];
  const available = record?.decision === 'approve' ? record.effective_states.filter(state => state.state === 'approved' && state.decision_id === record.decision_id) : [];
  return <View style={styles.panel} testID="team-visual-decision-panel">
    {client && mode === 'review' && !locked && !prepared && !expired ? <View style={styles.actions}>
      <TouchableOpacity accessibilityRole="button" accessibilityLabel="准备采用此设计" disabled={busy || !canApprove} onPress={() => void prepare('approve')} style={styles.button}><Text style={[styles.text, !canApprove && styles.muted]}>采用此设计</Text></TouchableOpacity>
      <TouchableOpacity accessibilityRole="button" accessibilityLabel="准备退回此设计" disabled={busy} onPress={() => void prepare('reject')} style={styles.button}><Text style={styles.text}>退回修改</Text></TouchableOpacity>
    </View> : null}
    {mode === 'review' && !canApprove && !locked ? <Text style={styles.note}>全部原图展示回执完成后方可采用。</Text> : null}
    {message ? <Text accessibilityRole="alert" style={styles.note}>{message}</Text> : null}
    {ready ? <View style={styles.confirmation}>
      <Text style={styles.text}>{prepared?.kind === 'revoke' ? '确认撤回选中状态' : `确认${decisionName(prepared!.value.ready.schema === 'team-visual-decision-ready/v1' ? prepared!.value.ready.decision : 'revoke')}`}</Text>
      <Text style={styles.note}>版本校验：{ready.expectedDecisionVersion} · 确认有效至 {new Date(ready.expiresAtMs).toLocaleTimeString()}</Text>
      <ScrollView style={styles.states}><Text style={styles.note}>{selectedStates.join('、')}</Text></ScrollView>
      <TextInput accessibilityLabel="设计决定说明" placeholder="请填写采用、退回或撤回的说明" placeholderTextColor="#a7afbd" value={inputText}
        onChangeText={value => { text.current = value; setInputText(value); }} multiline maxLength={4096} style={styles.input} editable={!busy} />
      <TouchableOpacity accessibilityRole="button" accessibilityLabel="确认提交设计决定" disabled={busy || !inputText.trim()} onPress={() => void commit(prepared)} style={styles.button}><Text style={styles.text}>确认提交</Text></TouchableOpacity>
    </View> : null}
    {unknownCommand ? <TouchableOpacity accessibilityRole="button" accessibilityLabel="查回本次设计决定" disabled={busy} onPress={() => void lookup(unknownCommand)} style={styles.button}><Text style={styles.text}>查回本次结果</Text></TouchableOpacity> : null}
    {client && (mode === 'recovery' || locked) ? <TouchableOpacity accessibilityRole="button" accessibilityLabel="刷新设计决定记录" disabled={busy} onPress={() => void list()} style={styles.button}><Text style={styles.text}>查询记录</Text></TouchableOpacity> : null}
    <ScrollView style={styles.records} nestedScrollEnabled>
      {mode === 'recovery' && directory ? <View>
        <Text style={styles.text}>项目设计决定</Text>
        <Text style={styles.note}>{client ? '包含其他终端记录；点击后核实当前状态。' : '当前终端仅支持查看历史记录。摘要不代表当前状态，不能据此操作或撤回。'}</Text>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="刷新项目设计决定目录" disabled={busy} style={styles.button} onPress={() => void listDirectory()}><Text style={styles.text}>刷新项目记录</Text></TouchableOpacity>
        {historyMessage ? <Text style={styles.note}>{historyMessage}</Text> : null}
        {history.map(entry => client ? <TouchableOpacity key={entry.decision_id} accessibilityRole="button" accessibilityLabel={`查看项目设计决定 ${entry.decision_id}`} disabled={busy} style={styles.row} onPress={() => void selectHistory(entry)}>
          <Text style={styles.text}>{decisionName(entry.decision)} · 记录版本 {entry.recorded_version}</Text>
          <Text style={styles.note}>{new Date(entry.created_at_ms).toLocaleString()}</Text>
        </TouchableOpacity> : <View key={entry.decision_id} style={styles.row} testID={`design-history-${entry.decision_id}`}>
          <Text style={styles.text}>{decisionName(entry.decision)} · 记录版本 {entry.recorded_version}</Text>
          <Text style={styles.note}>{new Date(entry.created_at_ms).toLocaleString()}</Text>
        </View>)}
        {historyCursor ? <TouchableOpacity accessibilityRole="button" accessibilityLabel="查看更多项目设计决定" disabled={busy} style={styles.button} onPress={() => void listDirectory(historyCursor)}><Text style={styles.text}>查看更多项目记录</Text></TouchableOpacity> : null}
      </View> : null}
      {mode === 'recovery' && rows.length > 0 ? <Text style={styles.text}>本机操作与待查回结果</Text> : null}
      {rows.map(entry => <TouchableOpacity key={entry.commandId} accessibilityRole="button" accessibilityLabel={`查看设计操作 ${entry.commandId}`} disabled={busy} style={styles.row} onPress={() => void selectRecord(entry)}>
        <Text style={styles.text}>{entry.action === 'team.visual_review.revoke' ? '撤回' : decisionName(entry.decision)} · {entry.status === 'recorded' ? '已记录，点击核实当前状态' : '结果待查回'}</Text>
        <Text style={styles.note}>{new Date(entry.createdAtMs).toLocaleString()}</Text>
      </TouchableOpacity>)}
      {record ? <View><Text style={styles.note}>记录版本 {record.recorded_version} / 当前版本 {record.current_scope_version}</Text>
        {record.effective_states.map(state => <Text key={state.state_id} style={styles.note}>{state.state_id}：{stateName(state.state)}{state.decision_id !== record.decision_id ? '（后续决定已更新）' : ''}</Text>)}
      </View> : null}
      {client && mode === 'recovery' && available.length > 0 && !locked && !prepared && !expired ? <View>
        <Text style={styles.note}>选择仍由本记录批准、需要撤回的状态：</Text>
        {available.map(state => <TouchableOpacity key={state.state_id} accessibilityRole="checkbox" accessibilityState={{ checked: selected.includes(state.state_id) }}
          accessibilityLabel={`撤回状态 ${state.state_id}`} disabled={busy} style={styles.row} onPress={() => { try { check(); if (life.current.busy || life.current.wrote) return; setSelected(values => values.includes(state.state_id) ? values.filter(id => id !== state.state_id) : [...values, state.state_id]); } catch { failSurface(); } }}>
          <Text style={styles.text}>{selected.includes(state.state_id) ? '☑' : '☐'} {state.state_id}</Text>
        </TouchableOpacity>)}
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="准备撤回选中状态" disabled={busy || !selected.length} style={styles.button} onPress={() => void prepareRevoke()}><Text style={styles.text}>撤回选中状态</Text></TouchableOpacity>
      </View> : null}
    </ScrollView>
  </View>;
}

const styles = StyleSheet.create({
  panel: { paddingHorizontal: 16, paddingTop: 8, borderTopWidth: 1, borderTopColor: '#353a45' },
  actions: { flexDirection: 'row', justifyContent: 'space-around', flexWrap: 'wrap' },
  button: { minHeight: 48, paddingHorizontal: 12, justifyContent: 'center', alignItems: 'center' },
  text: { color: '#fff', fontSize: 15 }, muted: { color: '#8992a4' }, note: { color: '#c2c8d2', fontSize: 13, marginVertical: 4 },
  confirmation: { gap: 4 }, states: { maxHeight: 56 }, records: { maxHeight: 200 },
  row: { minHeight: 48, paddingVertical: 8, borderBottomWidth: 1, borderBottomColor: '#353a45' },
  input: { color: '#fff', backgroundColor: '#242833', borderRadius: 6, minHeight: 48, maxHeight: 88, padding: 10 },
});
