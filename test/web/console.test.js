import { afterEach, describe, expect, it } from 'vitest';
import { consoleHarness, settle } from './harness.js';

let h;
afterEach(() => h?.close());
const row = { id: 'record/1', name: '测试记录', code: 'C1', status: 'active' };
const answer = ({ url, method = 'GET' }) => {
  if (url.endsWith('/admin/me')) return { body: { name: '测试管理员', permissions: '*=rw' } };
  if (url.endsWith('/session')) return { body: { access_token: 'new-token', name: '测试管理员', permissions: '*=rw' } };
  if (url.includes('/question-banks/') && method === 'GET') return { body: { questionBank: { ...row, courseCodes: ['C1'], questions: [] } } };
  return { body: { items: [row], total: 1, deleted: 1 } };
};

describe('console authentication and permissions', () => {
  it('logs in, persists identity, signs out and removes stored credentials', async () => {
    h = await consoleHarness({ authenticated: false, respond: answer });
    expect(h.vm.logged).toBe(false);
    h.vm.loginForm.key = 'admin-key';
    await h.vm.login();
    expect(h.vm.logged).toBe(true);
    expect(localStorage.getItem('control_admin')).toBe('new-token');
    expect(h.vm.adminName).toBe('测试管理员');
    await h.vm.logout();
    expect(h.vm.logged).toBe(false);
    expect(localStorage.getItem('control_admin')).toBeNull();
  });

  it.each([401, 403, 500])('reports HTTP %i and clears only expired sessions', async status => {
    h = await consoleHarness({ respond: answer });
    h.respond(() => ({ status, body: { error: { code: 'denied', message: '访问失败' } } }));
    await expect(h.vm.loadUsers()).rejects.toMatchObject({ status, code: 'denied', message: '访问失败' });
    await h.vm.sortUsers([]);
    expect(h.vm.logged).toBe(status !== 401);
    expect(h.vm.error).toBe(status === 401 ? '' : '访问失败');
    expect(h.vm.loading).toBe(false);
  });

  it('limits navigation to granted modules', async () => {
    h = await consoleHarness({ permissions: 'school-calendar=r,settings-storage=rw', respond: ({url}) => ({ body: url.endsWith('/me') ? { permissions: 'school-calendar=r,settings-storage=rw' } : {} }) });
    expect(h.vm.canRead('school-calendar')).toBe(true);
    expect(h.vm.canWrite('school-calendar')).toBe(false);
    expect(h.vm.canRead('admins')).toBe(false);
    expect(h.vm.visibleNav.map(n => n.key)).toEqual(['app-config', 'web-config']);
    h.vm.switchView('admins');
    await settle();
    expect(h.vm.view).toBe('app-config');
    expect(h.vm.appConfigTab).toBe('calendar');
  });
});

describe('question bank editor', () => {
  it('validates bank JSON, saves current course arrays and preserves edit IDs only in URLs', async () => {
    h = await consoleHarness({ respond: answer });
    await h.vm.openNewBank();
    expect(h.vm.bankDialog).toBe(true);
    for (const text of ['invalid', '[]', 'null', '{}']) {
      h.vm.bankJSON = text;
      await h.vm.saveBank();
      expect(h.vm.error).not.toBe('');
    }
    h.vm.bankJSON = JSON.stringify({ questionBank: { name: '题库', courseCode: 'old' } });
    h.vm.bankCourseCodes = [' C1 ', ''];
    await h.vm.saveBank();
    const post = h.requests.find(r => r.method === 'POST' && r.url.endsWith('/question-banks'));
    expect(JSON.parse(post.body).questionBank).toEqual({ name: '题库', courseCodes: ['C1'] });
    await h.vm.editBank(row);
    await h.vm.saveBank();
    expect(h.requests.some(r => r.method === 'PUT' && r.url.endsWith('record%2F1'))).toBe(true);
    h.vm.bankEditing = true;
    h.vm.bankJSON = '{"name":"题库"}';
    await h.vm.saveBank();
    expect(h.vm.error).toContain('ID');
    h.vm.setBankDialog(false);
    expect(h.vm.bankDialog).toBe(false);
  });
});
