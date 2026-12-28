import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { ActivityIndicator, AppState, Modal, ScrollView, StyleSheet, Text, TouchableOpacity, View } from 'react-native';
import { useFocusEffect } from 'expo-router';
import type { TeamVisualReviewCandidate, TeamVisualReviewScope } from '@codex-mobile/protocol';
import type { TeamVisualReviewSession } from '../terminal-control/team-visual-review-session';
import { TeamVisualReviewModal } from './TeamVisualReviewModal';
import { TeamVisualDecisionPanel } from './TeamVisualDecisionPanel';
import type { TeamVisualDecisionClient } from '../terminal-control/team-visual-decision-client';
import type { TeamVisualDecisionDirectoryClient } from '../terminal-control/team-visual-decision-directory-client';

type Props = {
  /** True only for the authoritative current team thread and negotiated visual
   * capability. This entry never probes ordinary sessions by sending a list. */
  enabled: boolean;
  ownerKey: string;
  scope: TeamVisualReviewScope;
  capture(scope: TeamVisualReviewScope, isCurrentWorkspace: () => boolean): TeamVisualReviewSession;
  decisionsEnabled?: boolean;
  /** Verified New API project hint, never the native workspace project ID. */
  projectId?: string;
  captureDecisions?(scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean): TeamVisualDecisionClient;
  directoryEnabled?: boolean;
  captureDirectory?(scope: TeamVisualReviewScope, projectId: string, isCurrentWorkspace: () => boolean): TeamVisualDecisionDirectoryClient;
};
type Attempt = { ownerKey: string; scopeKey: string; projectId?: string; kind: 'review' | 'recovery'; session: TeamVisualReviewSession | null; decisions: TeamVisualDecisionClient | null; directory: TeamVisualDecisionDirectoryClient | null };
type Opened = Awaited<ReturnType<TeamVisualReviewSession['open']>>;

export function TeamVisualReviewEntry({ enabled, ownerKey, scope, capture, decisionsEnabled = false, projectId, captureDecisions, directoryEnabled = false, captureDirectory }: Props) {
  const [phase, setPhase] = useState<'closed' | 'loading' | 'directory' | 'opening' | 'reviewing' | 'recovery' | 'error'>('closed');
  const [candidates, setCandidates] = useState<readonly TeamVisualReviewCandidate[]>([]);
  const [cursor, setCursor] = useState('');
  const [opened, setOpened] = useState<Opened | null>(null);
  const [focused, setFocused] = useState(false);
  const [receiptReady, setReceiptReady] = useState(false), [recoveryShown, setRecoveryShown] = useState(false);
  const decisionsReady = decisionsEnabled === true && typeof projectId === 'string' && /^[a-f0-9]{32}$/.test(projectId) && typeof captureDecisions === 'function';
  const directoryReady = directoryEnabled === true && typeof projectId === 'string' && /^[a-f0-9]{32}$/.test(projectId) && typeof captureDirectory === 'function';
  const recoveryReady = decisionsReady || directoryReady;
  const scopeKey = JSON.stringify([scope.expectedRuntimeInstanceId, scope.expectedAppServerInstanceId, scope.threadId]);
  const live = useRef({ mounted: false, focused: false, foreground: AppState.currentState === 'active', enabled, ownerKey, decisionsReady, directoryReady, projectId, scopeKey });
  Object.assign(live.current, { enabled, ownerKey, decisionsReady, directoryReady, projectId, scopeKey });
  const active = useRef<Attempt | null>(null);
  const dispose = (attempt: Attempt | null) => {
    attempt?.decisions?.close();
    attempt?.directory?.close();
    if (attempt?.session) void attempt.session.close().catch(() => console.warn('[team-visual] original cleanup failed'));
  };
  const close = () => {
    const previous = active.current; active.current = null;
    dispose(previous);
    if (live.current.mounted) { setPhase('closed'); setOpened(null); setCandidates([]); setCursor(''); setReceiptReady(false); setRecoveryShown(false); }
  };
  const isCurrent = (attempt: Attempt) => {
    const current = live.current;
    return current.mounted && current.focused && current.foreground && (attempt.kind === 'review' ? current.enabled : current.decisionsReady || current.directoryReady)
      && AppState.currentState === 'active' && current.ownerKey === attempt.ownerKey && current.scopeKey === attempt.scopeKey
      && current.projectId === attempt.projectId && active.current === attempt && (!attempt.directory || current.directoryReady);
  };
  const check = (attempt: Attempt) => {
    if (!isCurrent(attempt)) throw new Error('设计稿已离开当前会话，请重新打开');
    attempt.session?.assertCurrent();
  };
  const fail = (attempt: Attempt) => {
    if (active.current !== attempt) return;
    active.current = null; dispose(attempt);
    if (live.current.mounted) { setOpened(null); setPhase('error'); }
  };
  useLayoutEffect(() => {
    live.current.mounted = true;
    return () => { live.current.mounted = false; const previous = active.current; active.current = null; dispose(previous); };
  }, []);
  useFocusEffect(useCallback(() => {
    live.current.focused = true; setFocused(true);
    return () => { live.current.focused = false; setFocused(false); close(); };
  }, []));
  useEffect(() => { close(); }, [ownerKey, enabled, decisionsReady, projectId, scopeKey]);
  useEffect(() => {
    const change = AppState.addEventListener('change', state => {
      live.current.foreground = state === 'active';
      if (state !== 'active') close();
    });
    const blur = AppState.addEventListener('blur', () => { live.current.foreground = false; close(); });
    const focus = AppState.addEventListener('focus', () => { live.current.foreground = AppState.currentState === 'active'; });
    const watch = setInterval(() => {
      const attempt = active.current; if (!attempt) return;
      try { check(attempt); } catch { fail(attempt); }
    }, 250);
    return () => { change.remove(); blur.remove(); focus.remove(); clearInterval(watch); };
  }, []);

  const list = async (attempt: Attempt, after = '') => {
    try {
      check(attempt); setPhase('loading');
      const result = await attempt.session!.list(after); check(attempt);
      setCandidates(previous => after ? [...previous, ...result.candidates] : result.candidates);
      setCursor(result.nextCandidateId); setPhase('directory');
    } catch { fail(attempt); }
  };
  const begin = () => {
    if (active.current || !enabled || !focused) return;
    const attempt: Attempt = { ownerKey, scopeKey, projectId, kind: 'review', session: null, decisions: null, directory: null }; active.current = attempt;
    try {
      check(attempt); attempt.session = capture(scope, () => isCurrent(attempt));
      if (decisionsReady) attempt.decisions = captureDecisions!(scope, projectId!, () => isCurrent(attempt) && live.current.decisionsReady);
      setCandidates([]); setCursor(''); setOpened(null); setReceiptReady(false); void list(attempt);
    } catch { fail(attempt); }
  };
  const open = async (candidate: Readonly<TeamVisualReviewCandidate>) => {
    const attempt = active.current;
    if (!attempt || phase !== 'directory') return;
    try {
      check(attempt); setPhase('opening');
      const result = await attempt.session!.open(candidate); check(attempt);
      setOpened(result); setPhase('reviewing');
    } catch { fail(attempt); }
  };
  const beginRecovery = () => {
    if (active.current || !recoveryReady || !focused) return;
    const attempt: Attempt = { ownerKey, scopeKey, projectId, kind: 'recovery', session: null, decisions: null, directory: null }; active.current = attempt;
    try {
      check(attempt);
      if (decisionsReady) attempt.decisions = captureDecisions!(scope, projectId!, () => isCurrent(attempt) && live.current.decisionsReady);
      if (directoryReady) {
        // Optional directory setup cannot hide this device's unknown commands.
        // A route/owner loss still fails the original decision client below.
        try { attempt.directory = captureDirectory!(scope, projectId!, () => isCurrent(attempt) && live.current.directoryReady); }
        catch (error) { check(attempt); if (!attempt.decisions) throw error; attempt.decisions.assertCurrent(); }
      }
      setRecoveryShown(false); setPhase('recovery');
    } catch { fail(attempt); }
  };
  // Stable loader identity avoids reloading the selected page on a receipt or
  // directory state render. It still checks the live attempt at every use.
  const loadOriginal = useCallback(async (image: Parameters<TeamVisualReviewSession['loadOriginal']>[0]) => {
    const attempt = active.current;
    if (!attempt) throw new Error('设计稿已关闭');
    check(attempt); const uri = await attempt.session!.loadOriginal(image); check(attempt); return uri;
  }, []);

  if (!enabled && !recoveryReady) return null;
  return <>
    {enabled ? <TouchableOpacity style={styles.entry} accessibilityRole="button" accessibilityLabel="查看团队设计稿" disabled={!focused || phase !== 'closed'} onPress={begin}>
      <Text style={styles.entryText}>团队设计稿</Text>
    </TouchableOpacity> : null}
    {recoveryReady ? <TouchableOpacity style={styles.entry} accessibilityRole="button" accessibilityLabel="查看设计决定与撤回记录" disabled={!focused || phase !== 'closed'} onPress={beginRecovery}>
      <Text style={styles.entryText}>设计决定记录</Text>
    </TouchableOpacity> : null}
    <Modal visible={phase !== 'closed' && phase !== 'reviewing'} transparent={false} animationType="none" onRequestClose={close} onShow={() => { if (phase === 'recovery' && active.current?.kind === 'recovery') setRecoveryShown(true); }}>
      <View style={styles.screen}>
        <View style={styles.bar}><Text style={styles.title}>团队设计稿</Text><TouchableOpacity style={styles.button} onPress={close} accessibilityRole="button" accessibilityLabel="关闭设计稿目录"><Text style={styles.text}>关闭</Text></TouchableOpacity></View>
        {phase === 'recovery' ? recoveryShown && (active.current?.decisions || active.current?.directory) ? <TeamVisualDecisionPanel client={active.current.decisions ?? undefined} directory={active.current.directory ?? undefined} mode="recovery" assertSurfaceCurrent={() => {
          const attempt = active.current; if (!attempt || attempt.kind !== 'recovery' || !recoveryShown) throw new Error('决定记录界面已关闭'); check(attempt);
        }} /> : null : phase === 'error' ? <Text accessibilityRole="alert" style={styles.message}>暂时无法查看设计稿，请关闭后重新打开。</Text>
          : phase === 'loading' || phase === 'opening' ? <ActivityIndicator color="#fff" />
            : <ScrollView contentContainerStyle={styles.list}>
              {candidates.length === 0 ? <Text style={styles.message}>当前团队还没有可查看的设计稿。</Text> : candidates.map(candidate => <TouchableOpacity
                key={candidate.candidateId} style={styles.candidate} accessibilityRole="button" onPress={() => void open(candidate)}>
                <Text style={styles.text}>设计稿 · 第 {candidate.revision} 版</Text>
                <Text style={styles.date}>{new Date(candidate.createdAt * 1000).toLocaleString()}</Text>
              </TouchableOpacity>)}
              {cursor ? <TouchableOpacity style={styles.button} accessibilityRole="button" onPress={() => { const attempt = active.current; if (attempt) void list(attempt, cursor); }}><Text style={styles.text}>查看更多</Text></TouchableOpacity> : null}
            </ScrollView>}
      </View>
    </Modal>
    {opened && phase === 'reviewing' ? <TeamVisualReviewModal presentation={opened.presentation} focused={focused}
      renderDecisions={decisionsReady && active.current?.decisions ? surface => {
        const attempt = active.current; if (!attempt?.decisions || !attempt.session) return null;
        return <TeamVisualDecisionPanel client={attempt.decisions} mode="review" review={attempt.session} reviewRevision={surface.revision} canApprove={surface.complete && receiptReady}
          assertSurfaceCurrent={() => { check(attempt); surface.assertCurrent(); }} />;
      } : undefined}
      reviewContext={decisionsReady ? active.current?.session ?? undefined : undefined}
      loadOriginal={loadOriginal} onClose={close} onDisplayed={(observation, assertSurfaceCurrent) => {
        const attempt = active.current; if (!attempt) return;
        try { check(attempt); void attempt.session!.recordDisplayed(observation, assertSurfaceCurrent).then(receipt => { check(attempt); if (receipt) setReceiptReady(true); }).catch(() => fail(attempt)); }
        catch { fail(attempt); }
      }} /> : null}
  </>;
}

const styles = StyleSheet.create({
  entry: { minHeight: 44, justifyContent: 'center', paddingHorizontal: 16 }, entryText: { color: '#6e8fff', fontSize: 15 },
  screen: { flex: 1, backgroundColor: '#14161b', paddingHorizontal: 16, paddingTop: 48, paddingBottom: 24 },
  bar: { flexDirection: 'row', alignItems: 'center', marginBottom: 20 }, title: { flex: 1, color: '#fff', fontSize: 19, fontWeight: '600' },
  button: { minHeight: 48, minWidth: 64, justifyContent: 'center', alignItems: 'center' },
  text: { color: '#fff', fontSize: 16 }, date: { color: '#c2c8d2', marginTop: 8 }, message: { color: '#c2c8d2', padding: 24, fontSize: 16 },
  list: { gap: 12 }, candidate: { padding: 18, borderRadius: 8, backgroundColor: '#242833', minHeight: 72 },
});
