// Integration excerpts from apps/mobile/app/terminal-thread/[id].tsx
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L25 ImportDeclaration
import { TeamVisualReviewEntry } from '../../lib/components/TeamVisualReviewEntry';

// L26 ImportDeclaration
import { hasTeamVisualReviewCapability, isTeamVisualReviewAvailable,
  hasTeamVisualDecisionCapability, hasTeamVisualDecisionDirectoryCapability, teamVisualDecisionProject, teamVisualDecisionDirectoryProject } from '../../lib/terminal-control/team-visual-availability';

// L171 PropertySignature
teamVisualReview?: unknown

// L329 FirstStatement
const [teamVisualReviewTarget, setTeamVisualReviewTarget] = useState<string | null>(null);

// L330 FirstStatement
const [teamVisualDecisionTarget, setTeamVisualDecisionTarget] = useState<{ ownerKey: string; projectId: string } | null>(null);

// L331 FirstStatement
const [teamVisualDirectoryTarget, setTeamVisualDirectoryTarget] = useState<{ ownerKey: string; projectId: string } | null>(null);

// L522 ExpressionStatement
setTeamVisualReviewTarget(null);

// L523 ExpressionStatement
setTeamVisualDecisionTarget(null);

// L524 ExpressionStatement
setTeamVisualDirectoryTarget(null);

// L725 IfStatement
if (!hasTeamVisualReviewCapability(status)) setTeamVisualReviewTarget(null);

// L726 IfStatement
if (!hasTeamVisualDecisionCapability(status)) setTeamVisualDecisionTarget(null);

// L727 IfStatement
if (!hasTeamVisualDecisionDirectoryCapability(status)) setTeamVisualDirectoryTarget(null);

// L868 ExpressionStatement
setTeamVisualReviewTarget(isTeamVisualReviewAvailable(status, result.thread, threadId)
        ? JSON.stringify([cacheTarget, accountSessionGeneration, current.runtimeInstanceId, current.appServerInstanceId, result.thread.projectId ?? null])
        : null);

// L872 ExpressionStatement
setTeamVisualDecisionTarget(decisionProject ? {
        ownerKey: JSON.stringify([cacheTarget, accountSessionGeneration, current.runtimeInstanceId, current.appServerInstanceId, result.thread.projectId ?? null]),
        projectId: decisionProject,
      } : null);

// L877 ExpressionStatement
setTeamVisualDirectoryTarget(directoryProject ? {
        ownerKey: JSON.stringify([cacheTarget, accountSessionGeneration, current.runtimeInstanceId, current.appServerInstanceId, result.thread.projectId ?? null]),
        projectId: directoryProject,
      } : null);

// L2159 JsxSelfClosingElement
<TeamVisualReviewEntry
          key={JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null, teamVisualDecisionTarget?.projectId ?? null, teamVisualDirectoryTarget?.projectId ?? null])}
          ownerKey={JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null, teamVisualDecisionTarget?.projectId ?? null, teamVisualDirectoryTarget?.projectId ?? null])}
          enabled={teamVisualReviewTarget === JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null])}
          decisionsEnabled={teamVisualDecisionTarget?.ownerKey === JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null])}
          directoryEnabled={teamVisualDirectoryTarget?.ownerKey === JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null])}
          projectId={teamVisualDecisionTarget?.projectId ?? teamVisualDirectoryTarget?.projectId}
          scope={{ threadId, expectedRuntimeInstanceId: fences.runtimeInstanceId, expectedAppServerInstanceId: fences.appServerInstanceId }}
          capture={control.captureTeamVisualReview}
          captureDecisions={control.captureTeamVisualDecisions}
          captureDirectory={control.captureTeamVisualDecisionDirectory}
        />
