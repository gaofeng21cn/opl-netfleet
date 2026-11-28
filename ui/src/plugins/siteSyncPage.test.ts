import { afterEach, expect, it, vi } from 'vitest';
// @ts-expect-error This packaged LuCI module is JavaScript outside the UI project.
import { mount } from '../../../plugins/site-sync/resources/page.js';

type Handler = (event: { currentTarget: ElementStub; preventDefault(): void }) => unknown;
type Child = ElementStub | string;

class ElementStub {
  readonly attributes = new Map<string, string>();
  readonly listeners = new Map<string, Handler>();
  children: Child[] = [];
  value = '';

  constructor(readonly tag: string) {}

  get disabled() { return this.hasAttribute('disabled'); }
  get textContent(): string { return this.children.map(child => typeof child === 'string' ? child : child.textContent).join(''); }
  hasAttribute(name: string) { return this.attributes.has(name); }
  setAttribute(name: string, value: unknown) {
    this.attributes.set(name, String(value));
    if (name === 'value') this.value = String(value);
  }
  append(...children: Child[]) { this.children.push(...children); }
  replaceChildren(...children: Child[]) { this.children = children; }
  findAll(tag: string): ElementStub[] {
    return this.children.flatMap(child => typeof child === 'string' ? [] :
      [...(child.tag === tag ? [child] : []), ...child.findAll(tag)]);
  }
  dispatch(event: string) {
    return this.listeners.get(event)?.({ currentTarget: this, preventDefault() {} });
  }
}

function luciElement(tag: string, attrs: Record<string, unknown> = {}, children?: unknown) {
  const node = new ElementStub(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (typeof value === 'function') node.listeners.set(key, value as Handler);
    // LuCI calls setAttribute() even for false. HTML tests presence for disabled.
    else if (value != null) node.setAttribute(key, value);
  }
  if (children != null) {
    for (const child of Array.isArray(children) ? children : [children]) {
      // LuCI tests the array itself for null and undefined, so entries stringify.
      node.append(child instanceof ElementStub ? child : String(child));
    }
  }
  return node;
}

const disconnected = { connected: false, hostname: 'OpenWrt' };
const connected = { connected: true, name: 'OpenWrt', site_id: 'test-site' };
const email = 'router@example.test';
const password = 'example-password';
const actionLabels = ['立即同步一次', '重新登录配对', '断开云端同步'];

async function setup({ readOnly = false, initiallyConnected = false } = {}) {
  vi.stubGlobal('E', luciElement);
  vi.stubGlobal('document', { createElement: (tag: string) => new ElementStub(tag) });
  vi.stubGlobal('FormData', class {
    constructor(private readonly form: ElementStub) {}
    get(name: string) {
      return this.form.findAll('input').find(input => !input.disabled && input.attributes.get('name') === name)?.value ?? null;
    }
  });

  const container = new ElementStub('section');
  const api = {
    read: vi.fn().mockResolvedValue(initiallyConnected ? connected : disconnected),
    call: vi.fn().mockResolvedValue(connected),
  };
  await mount({ container, api, signal: new AbortController().signal, scope: { effect() {} }, readOnly });
  expect(api.read).toHaveBeenCalledWith('status');
  return { container, api };
}

function input(container: ElementStub, name: string) {
  const field = container.findAll('input').find(node => node.attributes.get('name') === name);
  if (!field) throw new Error(`Missing input ${name}`);
  return field;
}

function button(container: ElementStub, label: string) {
  const control = container.findAll('button').find(node => node.textContent === label);
  if (!control) throw new Error(`Missing button ${label}`);
  return control;
}

function expectDisabled(node: ElementStub, disabled: boolean) {
  expect(node.hasAttribute('disabled')).toBe(disabled);
  expect(node.disabled).toBe(disabled);
  if (disabled) expect(node.attributes.get('disabled')).toBe('');
}

async function submitCredentials(container: ElementStub) {
  const submit = button(container, '登录并接入云端');
  expect(submit.attributes.get('type')).toBe('submit');
  expectDisabled(submit, false);
  input(container, 'email').value = email;
  input(container, 'password').value = password;
  const [form] = container.findAll('form');
  expect(form.listeners.has('submit')).toBe(true);
  await form.dispatch('submit');
}

afterEach(() => vi.unstubAllGlobals());

it('renders editable disconnected controls with LuCI attribute and child handling', async () => {
  const { container } = await setup();
  expect(container.textContent).not.toMatch(/null|undefined/);
  for (const name of ['email', 'password', 'name', 'cloud_origin', 'origin']) {
    expectDisabled(input(container, name), false);
  }
  expect(input(container, 'name').value).toBe('OpenWrt');
  expectDisabled(button(container, '登录并接入云端'), false);
});

it('submits FormData and enables the connected actions after enrollment', async () => {
  const { container, api } = await setup();
  api.read.mockResolvedValueOnce(connected);
  await submitCredentials(container);
  expect(api.call).toHaveBeenCalledWith('enroll', { email, password, name: 'OpenWrt' });
  expect(container.findAll('form')).toHaveLength(0);
  expect(container.textContent).not.toMatch(/null|undefined/);
  for (const label of actionLabels) expectDisabled(button(container, label), false);
});

it('reveals editable TOTP and retains credential drafts after requires_2fa', async () => {
  const { container, api } = await setup();
  api.call.mockRejectedValueOnce(new Error('requires_2fa'));
  await submitCredentials(container);
  expectDisabled(input(container, 'totp_code'), false);
  expectDisabled(button(container, '验证并接入云端'), false);
  expect(input(container, 'email').value).toBe(email);
  expect(input(container, 'password').value).toBe(password);
  expect(container.textContent).not.toMatch(/null|undefined/);
});

it('disables enrollment controls and connected actions in read-only mode', async () => {
  const { container, api } = await setup({ readOnly: true });
  for (const name of ['email', 'password', 'name', 'cloud_origin', 'origin']) {
    expectDisabled(input(container, name), true);
  }
  expectDisabled(button(container, '登录并接入云端'), true);
  await container.findAll('form')[0].dispatch('submit');
  expect(api.call).not.toHaveBeenCalled();

  const connectedView = await setup({ readOnly: true, initiallyConnected: true });
  for (const label of actionLabels) expectDisabled(button(connectedView.container, label), true);
});

it('shows one-click adoption banner for local unadopted subscriptions and recent receipts', async () => {
  vi.stubGlobal('E', luciElement);
  vi.stubGlobal('document', { createElement: (tag: string) => new ElementStub(tag) });
  const container = new ElementStub('section');
  const richStatus = {
    connected: true,
    name: 'Home',
    site_id: 'home',
    managed_subscriptions_mode: 'local',
    local_subscription_count: 4,
    recent_receipts: [{ id: 'cmd_1', kind: 'select_exit', ok: true, finished_at: '2026-11-29T00:00:00Z' }],
  };
  const api = {
    read: vi.fn().mockResolvedValue(richStatus),
    call: vi.fn().mockResolvedValue({ ...richStatus, managed_subscriptions_mode: 'cloud', adopted: { adopted_ids: ['mojie'] } }),
  };
  await mount({ container, api, signal: new AbortController().signal, scope: { effect() {} }, readOnly: false });
  expect(container.textContent).toContain('检测到本机有 4 个未托管订阅');
  expect(container.textContent).toContain('select_exit');
  expect(container.textContent).not.toMatch(/null|undefined/);
  await button(container, '导入本机订阅到云端').dispatch('click');
  expect(api.call).toHaveBeenCalledWith('adopt', {});
  expect(container.textContent).toContain('云端统一托管');
});
