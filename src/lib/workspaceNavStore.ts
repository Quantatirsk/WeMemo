import { useSyncExternalStore } from "react";

import { ArchiveService, type ConvSummary } from "../mygo";
import { assistantSessionStore } from "./assistantStore";
import { hasId } from "./format";
import type { LightboxTarget } from "./previewTypes";

export type WorkspaceKey = "messages" | "contacts" | "favorites" | "assistant" | "knowledge";
export type KnowledgeViewMode = "graph" | "glimmer";
export type ReturnOriginKind = "graph" | "glimmer" | "assistant";

export const WORKSPACE_ORDER: readonly WorkspaceKey[] = [
  "messages",
  "contacts",
  "favorites",
  "assistant",
  "knowledge",
];

export interface JumpState {
  convLid: string;
  msgLid: string;
  nonce: number;
}

export interface KnowledgeReturnState {
  origin: ReturnOriginKind;
  convLid?: string;
  msgLid?: string;
  threadId?: string;
}

export interface WorkspaceNavSnapshot {
  workspace: WorkspaceKey;
  knowledgeViewMode: KnowledgeViewMode;
  onboardingGlimmerOpen: boolean;
  knowledgeMounted: boolean;
  assistantMounted: boolean;
  glimmerMounted: boolean;
  activeConv: ConvSummary | null;
  jumpTarget: JumpState | null;
  knowledgeReturn: KnowledgeReturnState | null;
  inspectorOpen: boolean;
  chatCopilotOpen: boolean;
  profileUid: string | null;
  lightboxTarget: LightboxTarget | null;
  openExportModalOpen: boolean;
  aboutModalOpen: boolean;
}

export interface WorkspaceNavPort {
  resolveConversation(convLid: string): Promise<ConvSummary | null>;
  pinCopilotThread(threadId: string): void;
  clearCopilotPin(): void;
  promoteAssistantThread(threadId: string): void;
}

export interface JumpToChatOptions {
  knownConvs?: ConvSummary[];
  returnOrigin?: ReturnOriginKind;
  threadId?: string;
  openCopilot?: boolean;
}

export class WorkspaceNavStore {
  private readonly port: WorkspaceNavPort;
  private readonly listeners = new Set<() => void>();
  private jumpSeq = 0;
  private jumpNonce = 0;

  private snapshot: WorkspaceNavSnapshot = {
    workspace: "messages",
    knowledgeViewMode: "graph",
    onboardingGlimmerOpen: false,
    knowledgeMounted: false,
    assistantMounted: false,
    glimmerMounted: false,
    activeConv: null,
    jumpTarget: null,
    knowledgeReturn: null,
    inspectorOpen: false,
    chatCopilotOpen: false,
    profileUid: null,
    lightboxTarget: null,
    openExportModalOpen: false,
    aboutModalOpen: false,
  };

  constructor(port: WorkspaceNavPort) {
    this.port = port;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): WorkspaceNavSnapshot => this.snapshot;

  private emit(patch: Partial<WorkspaceNavSnapshot>): void {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const cb of this.listeners) {
      cb();
    }
  }

  // ---------------------------------------------------------------------------
  // Workspace & Glimmer Navigation
  // ---------------------------------------------------------------------------

  setWorkspace(ws: WorkspaceKey): void {
    const patch: Partial<WorkspaceNavSnapshot> = { workspace: ws };
    if (ws === "knowledge") {
      patch.knowledgeMounted = true;
      patch.knowledgeReturn = null;
      if (this.snapshot.knowledgeViewMode === "glimmer") {
        patch.glimmerMounted = true;
      }
    } else if (ws === "assistant") {
      patch.assistantMounted = true;
      patch.knowledgeReturn = null;
    }
    this.emit(patch);
  }

  openKnowledgeGraph(): void {
    this.emit({
      onboardingGlimmerOpen: false,
      knowledgeViewMode: "graph",
      knowledgeMounted: true,
      knowledgeReturn: null,
      workspace: "knowledge",
    });
  }

  openGlimmer(needsOnboarding: boolean): void {
    if (needsOnboarding) {
      this.emit({
        onboardingGlimmerOpen: true,
        glimmerMounted: true,
      });
      return;
    }
    this.emit({
      knowledgeViewMode: "glimmer",
      knowledgeMounted: true,
      glimmerMounted: true,
      knowledgeReturn: null,
      workspace: "knowledge",
    });
  }

  closeGlimmer(): void {
    this.emit({
      onboardingGlimmerOpen: false,
      knowledgeViewMode: "graph",
    });
  }

  toggleGlimmer(needsOnboarding: boolean): void {
    if (needsOnboarding) {
      const next = !this.snapshot.onboardingGlimmerOpen;
      this.emit({
        onboardingGlimmerOpen: next,
        glimmerMounted: next ? true : this.snapshot.glimmerMounted,
      });
      return;
    }
    if (
      this.snapshot.workspace === "knowledge" &&
      this.snapshot.knowledgeViewMode === "glimmer"
    ) {
      this.emit({ knowledgeViewMode: "graph" });
    } else {
      this.openGlimmer(false);
    }
  }

  // ---------------------------------------------------------------------------
  // Conversation Selection & Atomic Jump-to-Chat
  // ---------------------------------------------------------------------------

  selectConversation(conv: ConvSummary): void {
    this.jumpSeq += 1;
    this.port.clearCopilotPin();
    this.emit({
      activeConv: conv,
      jumpTarget: null,
      knowledgeReturn: null,
    });
  }

  syncActiveConversation(conv: ConvSummary | null): void {
    if (!conv) return;
    if (this.snapshot.activeConv === conv) return;
    this.emit({ activeConv: conv });
  }

  /**
   * Resolves a target conversation (from current selection, sidebar list, or Info.db lookup)
   * and atomically transitions workspace, jump anchor, return banner, and optional split Copilot.
   */
  async jumpToChat(
    convLid: string,
    msgLid?: string,
    opts?: JumpToChatOptions,
  ): Promise<boolean> {
    if (!hasId(convLid)) return false;
    const seq = ++this.jumpSeq;
    if (this.snapshot.profileUid !== null) {
      this.emit({ profileUid: null });
    }

    const targetMsg = hasId(msgLid) ? msgLid! : "";
    let targetConv: ConvSummary | null =
      this.snapshot.activeConv?.lid === convLid
        ? this.snapshot.activeConv
        : opts?.knownConvs?.find((c) => c.lid === convLid) ?? null;

    if (!targetConv) {
      try {
        targetConv = await this.port.resolveConversation(convLid);
      } catch {
        targetConv = null;
      }
      if (seq !== this.jumpSeq || !targetConv || !hasId(targetConv.lid)) {
        return false;
      }
    }

    const nextJump: JumpState | null = targetMsg
      ? { convLid, msgLid: targetMsg, nonce: ++this.jumpNonce }
      : null;

    const patch: Partial<WorkspaceNavSnapshot> = {
      onboardingGlimmerOpen: false,
      workspace: "messages",
      activeConv: targetConv,
      jumpTarget: nextJump,
    };

    if (opts?.returnOrigin) {
      patch.knowledgeReturn = {
        origin: opts.returnOrigin,
        convLid,
        msgLid: targetMsg || undefined,
        threadId: opts.threadId,
      };
    }

    if (opts?.openCopilot) {
      patch.inspectorOpen = false;
      patch.chatCopilotOpen = true;
      if (opts.threadId) {
        this.port.pinCopilotThread(opts.threadId);
      }
    }

    this.emit(patch);
    return true;
  }

  returnToOrigin(): void {
    const ret = this.snapshot.knowledgeReturn;
    if (!ret) return;
    if (ret.origin === "assistant") {
      this.port.clearCopilotPin();
      if (ret.threadId) {
        this.port.promoteAssistantThread(ret.threadId);
      }
      this.emit({
        knowledgeReturn: null,
        chatCopilotOpen: false,
        assistantMounted: true,
        workspace: "assistant",
      });
      return;
    }
    this.emit({
      knowledgeReturn: null,
      knowledgeViewMode: ret.origin,
      knowledgeMounted: true,
      glimmerMounted: ret.origin === "glimmer" ? true : this.snapshot.glimmerMounted,
      workspace: "knowledge",
    });
  }

  dismissKnowledgeReturn(): void {
    if (this.snapshot.knowledgeReturn !== null) {
      this.emit({ knowledgeReturn: null });
    }
  }

  promoteToAssistant(threadId: string): void {
    this.port.clearCopilotPin();
    this.port.promoteAssistantThread(threadId);
    this.emit({
      chatCopilotOpen: false,
      assistantMounted: true,
      knowledgeReturn: null,
      workspace: "assistant",
    });
  }

  // ---------------------------------------------------------------------------
  // Right-Rail Mutual Exclusion (GroupInspector vs Chat CopilotDrawer)
  // ---------------------------------------------------------------------------

  toggleInspector(): void {
    const next = !this.snapshot.inspectorOpen;
    if (next) {
      this.port.clearCopilotPin();
      this.emit({ inspectorOpen: true, chatCopilotOpen: false });
    } else {
      this.emit({ inspectorOpen: false });
    }
  }

  closeInspector(): void {
    if (this.snapshot.inspectorOpen) {
      this.emit({ inspectorOpen: false });
    }
  }

  toggleChatCopilot(): void {
    const next = !this.snapshot.chatCopilotOpen;
    if (next) {
      this.emit({ chatCopilotOpen: true, inspectorOpen: false });
    } else {
      this.port.clearCopilotPin();
      this.emit({ chatCopilotOpen: false });
    }
  }

  closeChatCopilot(): void {
    this.port.clearCopilotPin();
    if (this.snapshot.chatCopilotOpen) {
      this.emit({ chatCopilotOpen: false });
    }
  }

  // ---------------------------------------------------------------------------
  // Global Modals & Escape Stack
  // ---------------------------------------------------------------------------

  setProfileUid(uid: string | null): void {
    if (this.snapshot.profileUid !== uid) {
      this.emit({ profileUid: uid });
    }
  }

  setLightboxTarget(target: LightboxTarget | null): void {
    this.emit({ lightboxTarget: target });
  }

  setOpenExportModalOpen(open: boolean): void {
    if (this.snapshot.openExportModalOpen !== open) {
      this.emit({ openExportModalOpen: open });
    }
  }

  setAboutModalOpen(open: boolean): void {
    if (this.snapshot.aboutModalOpen !== open) {
      this.emit({ aboutModalOpen: open });
    }
  }

  /**
   * Handles global Escape priority: returns true if a layer was dismissed.
   * Leaves modal-managed Escape (Glimmer, OpenExportModal, AboutModal) untouched.
   */
  handleEscape(isGlimmerActive: boolean): boolean {
    if (
      isGlimmerActive ||
      this.snapshot.openExportModalOpen ||
      this.snapshot.aboutModalOpen
    ) {
      return false;
    }
    if (this.snapshot.lightboxTarget) {
      this.emit({ lightboxTarget: null });
      return true;
    }
    if (this.snapshot.profileUid !== null) {
      this.emit({ profileUid: null });
      return true;
    }
    if (this.snapshot.inspectorOpen) {
      this.emit({ inspectorOpen: false });
      return true;
    }
    return false;
  }
}

export function createWorkspaceNavPort(): WorkspaceNavPort {
  return {
    async resolveConversation(convLid: string): Promise<ConvSummary | null> {
      const resp = await ArchiveService.getMessageWindow({
        convLid,
        anchorLid: "",
        offset: -1,
        limit: 1,
      });
      return resp.conv && hasId(resp.conv.lid) ? resp.conv : null;
    },
    pinCopilotThread(threadId: string) {
      void assistantSessionStore.pinExternalThread("chatCopilot", threadId);
    },
    clearCopilotPin() {
      assistantSessionStore.clearExternalPin("chatCopilot");
    },
    promoteAssistantThread(threadId: string) {
      void assistantSessionStore.promoteToMain(threadId);
    },
  };
}

export function createWorkspaceNavStore(
  port: WorkspaceNavPort = createWorkspaceNavPort(),
): WorkspaceNavStore {
  return new WorkspaceNavStore(port);
}

export const workspaceNavStore = createWorkspaceNavStore();

export function useWorkspaceNav(): WorkspaceNavSnapshot {
  return useSyncExternalStore(
    workspaceNavStore.subscribe,
    workspaceNavStore.getSnapshot,
    workspaceNavStore.getSnapshot,
  );
}
