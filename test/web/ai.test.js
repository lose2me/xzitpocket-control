import { afterEach, describe, expect, it, vi } from 'vitest';
import { consoleHarness, settle } from './harness.js';

let h;
afterEach(() => h?.close());

const answer = ({ url, method = 'GET' }) => {
  if (url.endsWith('/admin/me')) return { body: { permissions: '*=rw' } };
  if (method === 'POST' && url.endsWith('/ai-analyses')) return { body: { items: [{ id: 't9' }], failed: [{ reason: '文件缺失' }] } };
  return { body: { items: [], total: 0, deleted: 1 } };
};

describe('AI analysis tasks', () => {
  it('queues, retries, cancels and downloads tasks, reporting partial failures', async () => {
    h = await consoleHarness({ respond: answer });
    await settle();
    await h.vm.enqueueAIItem({ id: 'r1' });
    expect(h.requests.find(r => r.method === 'POST' && r.url.endsWith('/ai-analyses')).body).toBe('{"resource_ids":["r1"]}');
    expect(h.vm.snackbar).toMatchObject({ show: true, color: 'warning' });
    expect(h.vm.snackbar.text).toContain('失败 1 个');

    h.vm.aiTasks = [{ id: 'paused-1', resource_id: 'r2', status: 'paused' }];
    await h.vm.enqueueAIItem({ id: 'r2' });
    expect(h.requests.some(r => r.url.endsWith('/ai-analyses/paused-1/retry'))).toBe(true);

    h.respond(() => ({ body: { items: [] } }));
    await h.vm.enqueueAIItem({ id: 'r3' });
    expect(h.vm.snackbar.text).toBe('已加入 0 个 AI 解析任务');

    window.confirm.mockReturnValueOnce(false);
    await h.vm.reanalyzeAITask({ resource_id: 'r3', resource_name: '期中' });
    expect(h.requests.filter(r => r.method === 'POST' && r.url.endsWith('/ai-analyses')).length).toBe(2);
    window.confirm.mockReturnValueOnce(true);
    await h.vm.reanalyzeAITask({ resource_id: 'r3', resource_name: '期中' });
    expect(h.requests.filter(r => r.method === 'POST' && r.url.endsWith('/ai-analyses')).length).toBe(3);

    await h.vm.retryAITask({ id: 't1' });
    expect(h.requests.some(r => r.url.endsWith('/ai-analyses/t1/retry'))).toBe(true);

    window.confirm.mockReturnValueOnce(false);
    await h.vm.cancelAITask({ id: 't2' });
    expect(h.requests.some(r => r.url.endsWith('/t2/cancel'))).toBe(false);
    window.confirm.mockReturnValueOnce(true);
    await h.vm.cancelAITask({ id: 't2' });
    expect(h.requests.some(r => r.url.endsWith('/t2/cancel'))).toBe(true);

    await h.vm.downloadAITask({ id: 't3', resource_name: '期末' }, 'more');
    expect(h.requests.some(r => r.url.endsWith('/t3/download?mode=more'))).toBe(true);
    await h.vm.downloadAITask({ id: 't4' });
    expect(h.requests.some(r => r.url.endsWith('/t4/download?mode=basic'))).toBe(true);
  });

  it('polls the AI task list only on the resources page while tasks are active', async () => {
    h = await consoleHarness({ respond: answer });
    await settle();
    h.vm.aiTasks = [{ id: 1, resource_id: 'r1', status: 'succeeded' }];
    h.clearRequests();
    await vi.advanceTimersByTimeAsync(3000);
    expect(h.requests.filter(r => r.url.includes('/ai-analyses?limit')).length).toBe(0);

    h.vm.switchView('resources');
    await settle();
    h.vm.aiTasks = [{ id: 1, resource_id: 'r1', status: 'running' }];
    h.clearRequests();
    await vi.advanceTimersByTimeAsync(1000);
    await settle();
    expect(h.requests.some(r => r.url.includes('/ai-analyses?limit'))).toBe(true);

    h.respond(() => ({ status: 401, body: { error: { message: '过期' } } }));
    h.vm.aiTasks = [{ id: 1, resource_id: 'r1', status: 'running' }];
    await vi.advanceTimersByTimeAsync(1000);
    await settle();
    expect(h.vm.logged).toBe(false);

    h.respond(() => ({ status: 500, body: { error: { message: '坏了' } } }));
    h.vm.logged = true;
    h.vm.aiTasks = [{ id: 1, resource_id: 'r1', status: 'queued' }];
    await vi.advanceTimersByTimeAsync(1000);
    await settle();
    expect(h.vm.logged).toBe(true);
  });
});
