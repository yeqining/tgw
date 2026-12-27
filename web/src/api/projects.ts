// 项目工作区、Spec Kit 闭环、草稿队列、附件、会话记忆与本地知识库接口调用（v0.3）。
// 由 index.ts 并入 api 对象，页面只通过 api 访问后端。

import { apiDelete, apiGet, apiPatch, apiPost, apiPostForm, apiPut, request } from './client';
import type {
  AcceptanceConfig,
  CreateDraftInput,
  CreateRAGInput,
  CreateSpecInput,
  PatchDraftInput,
  Project,
  ProjectDetail,
  ProjectInput,
  ProjectInspectResult,
  ProjectMemoryView,
  ProjectPatchInput,
  ProjectSpec,
  ProjectSpecDetail,
  RAGDocument,
  RAGDocumentDetail,
  RAGIndexState,
  RAGModelConfigInput,
  RAGModelConfigView,
  RAGModelKind,
  RAGModelSaveResult,
  RAGModelTestResult,
  RAGReindexResult,
  RAGSearchResponse,
  ReviseSpecInput,
  TaskAttachment,
  TaskDraft,
} from './types';

/** POST /api/projects/{id}/drafts/dispatch 的响应（v0.5 起由任务工作台批量受理）。 */
export interface DraftDispatchResult {
  requestId: string;
  projectId: number;
  items: { draftId: number; status: string; workbenchTaskRef?: string; version: number }[];
}

export const projectCalls = {
  getProjectAcceptance: (id: number) => apiGet<AcceptanceConfig>(`/projects/${id}/acceptance`),
  putProjectAcceptance: (id: number, config: AcceptanceConfig) =>
    apiPut<AcceptanceConfig>(`/projects/${id}/acceptance`, config),
  // 项目 CRUD 与目录探测
  listProjects: () => apiGet<{ items: Project[] }>('/projects'),
  inspectProjectDir: (cwd: string) => apiPost<ProjectInspectResult>('/projects/inspect', { cwd }),
  createProject: (input: ProjectInput) => apiPost<Project>('/projects', input),
  getProject: (id: number) => apiGet<ProjectDetail>(`/projects/${id}`),
  patchProject: (id: number, input: ProjectPatchInput) => apiPatch<Project>(`/projects/${id}`, input),
  deleteProject: (id: number, cleanTmp = false) =>
    apiDelete<{ status: string }>(`/projects/${id}`, cleanTmp ? { cleanTmp: 1 } : undefined),

  // Spec Kit 三步闭环
  listProjectSpecs: (projectId: number) => apiGet<{ items: ProjectSpec[] }>(`/projects/${projectId}/specs`),
  createProjectSpec: (projectId: number, input: CreateSpecInput) =>
    apiPost<ProjectSpecDetail>(`/projects/${projectId}/specs`, input),
  getProjectSpec: (projectId: number, specId: number) =>
    apiGet<ProjectSpecDetail>(`/projects/${projectId}/specs/${specId}`),
  reviseProjectSpec: (projectId: number, specId: number, input: ReviseSpecInput) =>
    apiPost<ProjectSpecDetail>(`/projects/${projectId}/specs/${specId}/revise`, input),
  confirmProjectSpec: (projectId: number, specId: number) =>
    apiPost<ProjectSpecDetail>(`/projects/${projectId}/specs/${specId}/confirm`),
  generateSpecQueue: (projectId: number, specId: number) =>
    apiPost<{ items: TaskDraft[] }>(`/projects/${projectId}/specs/${specId}/generate-queue`),

  // 待调度草稿队列
  listProjectDrafts: (projectId: number, query: { status?: string; specSessionId?: number } = {}) =>
    apiGet<{ items: TaskDraft[] }>(`/projects/${projectId}/drafts`, { ...query }),
  createProjectDraft: (projectId: number, input: CreateDraftInput) =>
    apiPost<TaskDraft>(`/projects/${projectId}/drafts`, input),
  patchProjectDraft: (projectId: number, draftId: number, input: PatchDraftInput) =>
    apiPatch<TaskDraft>(`/projects/${projectId}/drafts/${draftId}`, input),
  deleteProjectDraft: (projectId: number, draftId: number) =>
    apiDelete<{ status: string }>(`/projects/${projectId}/drafts/${draftId}`),
  reorderProjectDrafts: (projectId: number, ids: number[]) =>
    apiPost<{ items: TaskDraft[] }>(`/projects/${projectId}/drafts/reorder`, { ids }),
  dispatchProjectDrafts: (projectId: number, draftIds: number[] = [], requestId?: string) =>
    request<DraftDispatchResult>('POST', `/projects/${projectId}/drafts/dispatch`, {
      body: { draftIds },
      ...(requestId ? { headers: { 'X-Request-Id': requestId } } : {}),
    }),

  // 附件（落盘在 .tmp/<uuid>/attachments/）
  listProjectAttachments: (projectId: number, query: { draftId?: number; taskId?: number } = {}) =>
    apiGet<{ items: TaskAttachment[] }>(`/projects/${projectId}/attachments`, { ...query }),
  uploadProjectAttachment: (projectId: number, file: File, opts: { draftId?: number; taskId?: number } = {}) => {
    const fd = new FormData();
    fd.append('file', file);
    if (opts.draftId) fd.append('draftId', String(opts.draftId));
    if (opts.taskId) fd.append('taskId', String(opts.taskId));
    return apiPostForm<TaskAttachment>(`/projects/${projectId}/attachments`, fd);
  },
  deleteProjectAttachment: (projectId: number, attId: number) =>
    apiDelete<{ status: string }>(`/projects/${projectId}/attachments/${attId}`),

  // 会话记忆（存放在 .tgw/memory/<uuid>/）
  getProjectMemory: (projectId: number) => apiGet<ProjectMemoryView>(`/projects/${projectId}/memory`),
  putProjectMemory: (projectId: number, content: string) =>
    apiPut<{ content: string }>(`/projects/${projectId}/memory`, { content }),
  getProjectMemoryFile: (projectId: number, name: string) =>
    apiGet<{ name: string; content: string }>(`/projects/${projectId}/memory/files/${encodeURIComponent(name)}`),

  // 本地知识库 RAG 与 FTS5 检索
  listRAGDocuments: (query: { projectId?: number; scope?: 'global' | 'all' } = {}) =>
    apiGet<{ items: RAGDocument[] }>('/rag/documents', { ...query }),
  createRAGDocument: (input: CreateRAGInput) => apiPost<RAGDocumentDetail>('/rag/documents', input),
  uploadRAGDocument: (file: File, opts: { projectId?: number | null; title?: string } = {}) => {
    const fd = new FormData();
    fd.append('file', file);
    if (opts.title) fd.append('title', opts.title);
    if (opts.projectId) fd.append('projectId', String(opts.projectId));
    return apiPostForm<RAGDocumentDetail>('/rag/documents', fd);
  },
  getRAGDocument: (docId: number) => apiGet<RAGDocumentDetail>(`/rag/documents/${docId}`),
  deleteRAGDocument: (docId: number) => apiDelete<{ status: string }>(`/rag/documents/${docId}`),
  searchRAG: (query: { q: string; projectId?: number; includeGlobal?: boolean; limit?: number }) =>
    apiGet<RAGSearchResponse>('/rag/search', {
      q: query.q,
      projectId: query.projectId,
      includeGlobal: query.includeGlobal === false ? '0' : undefined,
      limit: query.limit,
    }),

  // 知识库嵌入 / 重排模型配置、连接测试、索引状态与重新索引（v0.3 FR-238 ~ FR-248）
  getRAGModel: (kind: RAGModelKind) => apiGet<RAGModelConfigView>(`/rag/models/${kind}`),
  putRAGModel: (kind: RAGModelKind, input: RAGModelConfigInput) =>
    apiPut<RAGModelSaveResult>(`/rag/models/${kind}`, input),
  testRAGModel: (kind: RAGModelKind, input: RAGModelConfigInput) =>
    apiPost<RAGModelTestResult>(`/rag/models/${kind}/test`, input),
  getRAGIndexState: () => apiGet<RAGIndexState>('/rag/index-state'),
  reindexRAG: (docId?: number) => apiPost<RAGReindexResult>('/rag/reindex', docId ? { docId } : {}),
};
