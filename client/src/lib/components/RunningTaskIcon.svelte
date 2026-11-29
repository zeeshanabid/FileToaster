<script lang="ts">
import { runningCount, queuedCount, activeCount, taskList, taskLabel, cancelTaskAction, combinedTaskList, combinedRunningCount, combinedQueuedCount, combinedActiveCount, taskPanelOpen, clearCompletedTasks } from '$lib/store/tasks';
import { taskNotification } from '$lib/store/notifications';
import { formatRate, formatSize } from '$lib/fs/format';
import type { Task, SearchMeta } from '$lib/fs/api';
import { uploadManager } from '$lib/fs/upload';
import { onMount, onDestroy } from 'svelte';
import Portal from './Portal.svelte';

// Local open state, synced with the global taskPanelOpen store
let open = $state(false);
let notification = $state<{ taskId: string; label: string } | null>(null);
let notificationTimeout: ReturnType<typeof setTimeout> | null = null;

// Sync with global store
$effect(() => {
  open = $taskPanelOpen;
});

// Subscribe to task notifications
$effect(() => {
  const unsubscribe = taskNotification.subscribe((value) => {
    if (value && !open) {
      notification = value;
      // Clear any existing timeout
      if (notificationTimeout) {
        clearTimeout(notificationTimeout);
      }
      // Auto-hide after 3 seconds
      notificationTimeout = setTimeout(() => {
        notification = null;
        notificationTimeout = null;
      }, 3000);
    } else {
      notification = null;
    }
  });
  return () => {
    unsubscribe();
    if (notificationTimeout) {
      clearTimeout(notificationTimeout);
    }
  };
});

function togglePanel() {
  const newOpen = !open;
  open = newOpen;
  taskPanelOpen.set(newOpen);
}

async function on_cancel(task: Task) {
  if (task.status !== 'running' && task.status !== 'queued') return;
  // Local staging tasks carry the session id in meta and are cancelled through
  // the upload manager (the server has no tracked task for ingestion yet). A
  // finalize task is a normal server task and must be cancelled by its id.
  if (task.type === 'upload' && task.id.startsWith('staging-') && task.meta && (task.meta as any).staging) {
    const stagingTaskID = (task.meta as any).staging;
    try {
      await uploadManager.abort(stagingTaskID);
    } catch {
      // Ignore transport errors
    }
    return;
  }
  try {
    await cancelTaskAction(task.id);
  } catch {
    // The pool reports cancellation itself; ignore transport errors.
  }
}

// Hidden picker used only when a refreshed upload could not restore its file
// bytes (IndexedDB unavailable/full). Re-selecting the same files lets the
// upload continue from the chunks the server already has.
let resumeInput = $state<HTMLInputElement | null>(null);
let pendingResumeTaskID: string | null = null;

function openResumePicker(taskID: string) {
  pendingResumeTaskID = taskID;
  if (!resumeInput) return;
  // Folder uploads need webkitRelativePath values so the re-selected files can
  // be matched to the interrupted manifest by relative path.
  (resumeInput as HTMLInputElement & { webkitdirectory: boolean }).webkitdirectory =
    uploadManager.needsFolderSelection(taskID);
  resumeInput.multiple = true;
  resumeInput.value = '';
  resumeInput.click();
}

async function onResumeFilesPicked() {
  const taskID = pendingResumeTaskID;
  pendingResumeTaskID = null;
  const picked = resumeInput?.files ? Array.from(resumeInput.files) : [];
  if (resumeInput) resumeInput.value = '';
  if (!taskID || picked.length === 0) return;
  try {
    await uploadManager.resumeWithFiles(
      taskID,
      picked.map((f) => ({
        rel: (f.webkitRelativePath || f.name).replace(/^\/+/, ''),
        size: f.size,
        blob: f
      }))
    );
  } catch {
    // Ignore transport errors
  }
}

async function on_resume(task: Task) {
  if (task.type !== 'upload') return;
  if (task.status !== 'cancelled' && task.status !== 'failed') return;
  // Only a local staging task is resumable; a terminal finalize task has no
  // upload session left behind it.
  if (!task.id.startsWith('staging-')) return;
  const stagingTaskID = (task.meta as any)?.staging;
  if (!stagingTaskID) return;
  // If the file bytes could not be restored after a refresh, ask for the files
  // before starting (resuming without them would fail with "bytes are
  // missing"). This runs synchronously in the click handler so the browser
  // still treats the picker as user-initiated.
  if (uploadManager.needsFiles(stagingTaskID)) {
    openResumePicker(stagingTaskID);
    return;
  }
  try {
    const resumed = await uploadManager.resumeSession(stagingTaskID);
    if (!resumed && uploadManager.needsFiles(stagingTaskID)) {
      openResumePicker(stagingTaskID);
    }
  } catch {
    // Ignore transport errors
  }
}

function statusLabel(status: Task['status']): string {
  switch (status) {
    case 'queued':
      return 'Queued';
    case 'running':
      return 'Running';
    case 'finished':
      return 'Done';
    case 'failed':
      return 'Failed';
    case 'cancelled':
      return 'Cancelled';
  }
}
</script>

<div class="tasks">
  <button
    class="tasks-button"
    type="button"
    class:open={open}
    aria-haspopup="true"
    aria-expanded={open}
    aria-label="Tasks"
    title="Show tasks"
    onclick={togglePanel}
  >
    <span class="tasks-icon" aria-hidden="true">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
        <path d="M9 5H7a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2h-2" />
        <path d="M9 5a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2" />
        <path d="M9 14l2 2 4-4" />
      </svg>
    </span>
    {#if $combinedActiveCount > 0}
      <span class="badge" title={$combinedActiveCount + " task" + ($combinedActiveCount === 1 ? '' : 's') + " active"}>{$combinedActiveCount}</span>
    {/if}
  </button>

  {#if notification}
    <Portal passthrough>
      <div class="task-notification" role="status" aria-live="polite" aria-atomic="true">
        <span class="notification-icon">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="16" height="16">
            <path d="M9 5H7a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2h-2" />
            <path d="M9 5a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2" />
            <path d="M9 14l2 2 4-4" />
          </svg>
        </span>
        <span class="notification-text">{notification.label}</span>
      </div>
    </Portal>
  {/if}

  <input
    bind:this={resumeInput}
    class="resume-input"
    type="file"
    multiple
    tabindex="-1"
    aria-hidden="true"
    onchange={onResumeFilesPicked}
  />

  {#if open}
    <div class="popover" role="dialog" aria-label="Tasks">
        <div class="popover-head">
          Tasks
          {#if $combinedRunningCount > 0 || $combinedQueuedCount > 0}
            <span class="counts">
              {$combinedRunningCount} running{#if $combinedQueuedCount > 0}, {$combinedQueuedCount} queued{/if}
            </span>
          {/if}
          {#if $combinedTaskList.some(t => t.status === 'finished' || t.status === 'failed' || t.status === 'cancelled')}
            <button
              class="clear-btn"
              type="button"
              aria-label="Clear completed tasks"
              title="Clear completed tasks"
              onclick={clearCompletedTasks}
            >
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
                <path d="M3 6h18" />
                <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" />
                <path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
              </svg>
            </button>
          {/if}
        </div>
        {#if $combinedTaskList.length === 0}
          <div class="empty">No tasks yet.</div>
        {:else}
          <div class="task-list">
            {#each $combinedTaskList as task (task.id)}
              <div class="task" class:terminal={task.status === 'finished' || task.status === 'failed' || task.status === 'cancelled'}>
              <div class="task-row">
                <span class="task-name" title={taskLabel(task)}>{taskLabel(task)}</span>
                <span class="status status-{task.status}">{statusLabel(task.status)}</span>
                {#if task.status === 'running' || task.status === 'queued'}
                  <button
                    class="cancel"
                    type="button"
                    aria-label="Cancel task"
                    title="Cancel task"
                    onclick={() => on_cancel(task)}
                  >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" width="100%" height="100%">
                      <path d="M7 7l10 10M17 7L7 17" />
                    </svg>
                  </button>
                {:else if task.type === 'upload' && task.id.startsWith('staging-') && (task.status === 'cancelled' || task.status === 'failed')}
                  <button
                    class="resume"
                    type="button"
                    aria-label="Resume upload"
                    title="Resume upload"
                    onclick={() => on_resume(task)}
                  >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
                      <path d="M5 12h14" />
                      <path d="M12 5l7 7-7 7" />
                    </svg>
                  </button>
                {/if}
              </div>
              {#if task.status === 'running' || task.status === 'queued'}
                {#if task.type === 'search'}
                  <div class="bar search-bar" role="progressbar" aria-label="Progress" aria-valuemin="0" aria-valuemax="100">
                    <div class="search-bar-fill"></div>
                  </div>
                {:else if task.status === 'queued'}
                  <progress class="bar" max="100" aria-label="Progress"></progress>
                {:else}
                  <progress
                    class="bar"
                    value={Math.round(task.progress)}
                    max="100"
                    aria-label="Progress"
                  ></progress>
                {/if}
                <div class="meta">
                  {#if task.bytes.filesTotal > 0}
                    <span class="files">{task.bytes.filesDone} / {task.bytes.filesTotal} files</span>
                  {:else if task.bytes.filesDone > 0 && task.type !== 'search'}
                    <span class="files">{task.bytes.filesDone} files scanned</span>
                  {/if}
                  {#if task.type === 'search' && task.meta}
                    {#if (task.meta as any).scanned !== undefined}
                      <span class="files">{(task.meta as any).scanned} files scanned</span>
                    {/if}
                    {#if (task.meta as SearchMeta).matches !== undefined}
                      <span class="matches">{(task.meta as SearchMeta).matches} matches</span>
                    {/if}
                  {/if}
                  {#if task.bytes.total > 0}
                    <span class="bytes">{formatSize(task.bytes.done)} / {formatSize(task.bytes.total)}</span>
                  {/if}
                  {#if task.status === 'running' && task.bytes.ratePerSec > 0}
                    <span class="rate">{formatRate(task.bytes.ratePerSec)}</span>
                  {/if}
                </div>
              {:else}
                <div class="meta {task.status}">
                  {#if (task.status === 'failed' || task.status === 'cancelled') && task.error}
                    <span class="err">{task.error}</span>
                  {:else}
                    <span>{statusLabel(task.status)}</span>
                  {/if}
                </div>
              {/if}
            </div>
            {/each}
          </div>
        {/if}
      </div>
    {/if}
  </div>

<style>
  .tasks {
    position: relative;
  }
  .resume-input {
    position: absolute;
    width: 1px;
    height: 1px;
    opacity: 0;
    pointer-events: none;
    overflow: hidden;
  }
  .tasks-button {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    height: 38px;
    padding: 0 12px;
    background: rgba(255, 255, 255, 0.06);
    border: 1px solid rgba(255, 255, 255, 0.1);
    border-radius: 10px;
    color: var(--taskbar-text);
    cursor: pointer;
    transition: all 150ms ease;
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.03);
  }
  .tasks-button:hover,
  .tasks-button.open {
    background: rgba(255, 255, 255, 0.14);
    border-color: rgba(255, 255, 255, 0.18);
    box-shadow:
      0 2px 10px rgba(0, 0, 0, 0.2),
      inset 0 1px 0 rgba(255, 255, 255, 0.08);
  }
  .tasks-button:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .tasks-icon {
    display: grid;
    place-items: center;
    width: 18px;
    height: 18px;
    color: currentColor;
    opacity: 0.9;
  }
  .tasks-icon svg {
    width: 17px;
    height: 17px;
  }
  .badge {
    min-width: 18px;
    height: 18px;
    padding: 0 5px;
    border-radius: 9px;
    background: linear-gradient(135deg, var(--alert), var(--alert-strong));
    color: #fff;
    font-size: 11px;
    font-weight: 700;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    box-shadow: 0 2px 8px rgba(251, 113, 133, 0.35);
  }
  .popover {
    position: absolute;
    bottom: 54px;
    right: 0;
    width: 360px;
    max-height: 500px;
    overflow: auto;
    background: var(--surface);
    color: var(--text);
    border: 1px solid var(--border);
    border-radius: 14px;
    box-shadow: var(--shadow-popover);
    padding: 14px;
    z-index: 1000;
    animation: popover-in 140ms ease-out;
  }
  @keyframes popover-in {
    from {
      opacity: 0;
      transform: translateY(8px);
    }
    to {
      opacity: 1;
      transform: translateY(0);
    }
  }
  .popover-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    font-size: 11px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    color: var(--text-faint);
    margin-bottom: 12px;
    padding-bottom: 8px;
    border-bottom: 1px solid var(--border);
  }
  .counts {
    text-transform: none;
    letter-spacing: 0;
    font-weight: 600;
    color: var(--accent-strong);
  }
  .empty {
    font-size: 13px;
    color: var(--text-faint);
    padding: 16px 0;
    text-align: center;
  }
  .task-list {
    display: flex;
    flex-direction: column;
  }
  .task {
    padding: 10px 4px;
    border-top: 1px solid var(--border);
  }
  .task-list .task:first-child {
    border-top: none;
  }
  .task.terminal {
    opacity: 0.7;
  }
  .task-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .task-name {
    font-size: 13px;
    font-weight: 500;
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
  }
  .status {
    font-size: 10px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    flex: none;
  }
  .status-running {
    color: var(--accent-strong);
  }
  .status-queued {
    color: var(--text-muted);
  }
  .status-finished {
    color: var(--ok-strong);
  }
  .status-failed,
  .status-cancelled {
    color: var(--alert);
  }
  .cancel {
    display: grid;
    place-items: center;
    width: 22px;
    height: 22px;
    flex: none;
    background: transparent;
    border: none;
    border-radius: 6px;
    color: var(--text-muted);
    cursor: pointer;
    transition: all 120ms ease;
  }
  .cancel:hover {
    background: var(--alert);
    color: #fff;
  }
  .cancel svg {
    width: 12px;
    height: 12px;
  }
  .resume {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex: none;
    background: var(--ok-strong);
    border: none;
    border-radius: 8px;
    color: #fff;
    cursor: pointer;
    transition: all 120ms ease;
    box-shadow: 0 2px 8px rgba(34, 197, 94, 0.4);
  }
  .resume:hover {
    background: var(--ok);
    transform: scale(1.05);
    box-shadow: 0 4px 12px rgba(34, 197, 94, 0.5);
  }
  .resume:active {
    transform: scale(0.98);
  }
  .resume svg {
    width: 16px;
    height: 16px;
  }
  .clear-btn {
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    flex: none;
    background: transparent;
    border: none;
    border-radius: 6px;
    color: var(--text-muted);
    cursor: pointer;
    transition: all 120ms ease;
  }
  .clear-btn:hover {
    background: var(--alert);
    color: #fff;
  }
  .clear-btn svg {
    width: 14px;
    height: 14px;
  }
  .bar {
    width: 100%;
    height: 7px;
    border-radius: 999px;
    background: var(--surface-inset);
    overflow: clip;
    margin-top: 8px;
    appearance: none;
    border: 0;
  }

  /* WebKit/Blink: style the progress bar (fill) */
  .bar::-webkit-progress-bar {
    background: transparent;
  }

  .bar::-webkit-progress-value {
    background: linear-gradient(90deg, var(--accent), var(--accent-2));
    border-radius: 999px;
    transition: inline-size 180ms ease-out;
    box-shadow: 0 0 12px rgba(129, 140, 248, 0.4);
  }

  /* Firefox: style the progress bar (fill) */
  .bar::-moz-progress-bar {
    background: linear-gradient(90deg, var(--accent), var(--accent-2));
    border-radius: 999px;
    transition: inline-size 180ms ease-out;
    box-shadow: 0 0 12px rgba(129, 140, 248, 0.4);
  }

  /* Indeterminate state (queued) - animated fill */
  .bar:indeterminate {
    --progress-indeterminate-size: 30%;
    --progress-indeterminate-duration: 1.5s;
    animation: progress-indeterminate var(--progress-indeterminate-duration) infinite linear;
  }

  @media (prefers-reduced-motion: reduce) {
    .bar:indeterminate {
      --progress-indeterminate-duration: 10s;
    }
  }

  @keyframes progress-indeterminate {
    from {
      inline-size: var(--progress-indeterminate-size);
      transform: translateX(-100%);
    }
    to {
      inline-size: var(--progress-indeterminate-size);
      transform: translateX(100%);
    }
  }

  /* Apply indeterminate animation to pseudo-elements */
  .bar:indeterminate::-webkit-progress-value,
  .bar:indeterminate::-moz-progress-bar {
    animation: progress-indeterminate var(--progress-indeterminate-duration) infinite linear;
  }

  /* Search task progress bar - custom div-based (works in Chrome) */
  .bar.search-bar {
    width: 100%;
    height: 7px;
    border-radius: 999px;
    background: var(--surface-inset);
    overflow: hidden;
    position: relative;
  }
  .bar.search-bar .search-bar-fill {
    width: 100%;
    height: 100%;
    background: linear-gradient(90deg, var(--accent), var(--accent-2));
    background-size: 200% 100%;
    border-radius: 999px;
    animation: search-progress-move 1.5s linear infinite;
    box-shadow: 0 0 12px rgba(129, 140, 248, 0.4);
    transform-origin: left center;
  }

  @keyframes search-progress-move {
    0% {
      background-position: 0% 50%;
    }
    100% {
      background-position: 200% 50%;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .bar.search-bar .search-bar-fill {
      animation-duration: 10s;
    }
  }
  .meta {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
    margin-top: 6px;
    font-size: 11px;
    color: var(--text-muted);
  }
  .meta .err {
    color: var(--alert);
  }
  .files,
  .bytes,
  .rate {
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .task-notification {
    position: fixed;
    bottom: 82px;
    right: 12px;
    min-width: 200px;
    max-width: 320px;
    padding: 10px 14px;
    background: var(--surface);
    color: var(--text);
    border: 1px solid var(--border);
    border-radius: 10px;
    box-shadow: var(--shadow-popover);
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 12px;
    font-weight: 500;
    z-index: 1000001;
    animation: notification-in 200ms ease-out;
  }
  @keyframes notification-in {
    from {
      opacity: 0;
      transform: translateY(8px) scale(0.95);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }
  .notification-icon {
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    flex-shrink: 0;
    color: var(--accent-strong);
  }
  .notification-text {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>