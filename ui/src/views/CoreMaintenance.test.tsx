import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { DiagnosticWarnings } from './CoreMaintenance';

describe('DiagnosticWarnings', () => {
  it('renders nothing when warnings are empty or omitted', () => {
    expect(renderToStaticMarkup(<DiagnosticWarnings />)).toBe('');
    expect(renderToStaticMarkup(<DiagnosticWarnings warnings={[]} />)).toBe('');
  });

  it('renders warning title, detail, and remediation hint', () => {
    const html = renderToStaticMarkup(
      <DiagnosticWarnings
        warnings={[
          {
            code: 'tailscale_fw4_zone_missing',
            severity: 'warning',
            title: 'Tailscale 接口缺少 OpenWrt 防火墙放行规则',
            detail: '检测到接口 tailscale0 已启用，但 OpenWrt fw4 的 input 与 forward 链均未配置对应区域或放行规则。',
            hint: '请在 OpenWrt /etc/config/firewall 中新增独立 tailscale 区域。',
          },
        ]}
      />,
    );
    expect(html).toContain('Tailscale 接口缺少 OpenWrt 防火墙放行规则');
    expect(html).toContain('tailscale0');
    expect(html).toContain('处理建议：请在 OpenWrt /etc/config/firewall 中新增独立 tailscale 区域。');
  });
});
