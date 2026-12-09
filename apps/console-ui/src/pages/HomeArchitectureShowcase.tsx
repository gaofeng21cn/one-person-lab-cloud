import { Activity } from "lucide-react";

/**
 * 精密工程风矢量拓扑图（桌面端横向 3 栏 + 移动端纵向 3 阶双 SVG）
 * 严格遵循全站 Precision-Instrument 设计系统与 tokens.css 浅/深双模语义变量。
 */
export function HomeArchitectureShowcase() {
  return (
    <figure aria-label="OPL Cloud 系统协同拓扑图" className="access-showcase access-showcase--blueprint">
      <div className="blueprint-frame">
        <div aria-hidden="true" className="blueprint-frame__bar">
          <div className="blueprint-frame__title">
            <Activity size={14} />
            <span>SYSTEM TOPOLOGY · 本地与云端一体化协同架构</span>
          </div>
          <div className="blueprint-frame__legend">
            <span><i className="blueprint-dot blueprint-dot--accent" />统一控制链路</span>
            <span><i className="blueprint-dot blueprint-dot--ok" />受控云端服务</span>
          </div>
        </div>

        <div className="blueprint-canvas-wrap">
          <svg
            aria-label="桌面、命令行与 OPL Link 通过 OPL Cloud 统一控制台连接在线工作空间、OPL Gateway 与统一账单台账"
            className="blueprint-svg blueprint-svg--desktop"
            role="img"
            viewBox="0 0 880 344"
            xmlns="http://www.w3.org/2000/svg"
          >
            <defs>
              <pattern height="24" id="opl-blueprint-grid" patternUnits="userSpaceOnUse" width="24">
                <circle cx="1" cy="1" fill="var(--color-border)" r="1" />
              </pattern>
              <marker
                id="opl-arrow-blue"
                markerHeight="8"
                markerUnits="userSpaceOnUse"
                markerWidth="8"
                orient="auto"
                refX="6.5"
                refY="4"
                viewBox="0 0 8 8"
              >
                <path d="M 1.5 1 L 6.5 4 L 1.5 7" fill="none" stroke="var(--action)" strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.4" />
              </marker>
              <marker
                id="opl-arrow-ink"
                markerHeight="8"
                markerUnits="userSpaceOnUse"
                markerWidth="8"
                orient="auto"
                refX="6.5"
                refY="4"
                viewBox="0 0 8 8"
              >
                <path d="M 1.5 1 L 6.5 4 L 1.5 7" fill="none" stroke="var(--color-text-tertiary)" strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.4" />
              </marker>
            </defs>

            <rect fill="url(#opl-blueprint-grid)" height="344" width="880" x="0" y="0" />

            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="26" y="30">
              01 · 本地终端入口
            </text>
            <text fill="var(--action)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="302" y="30">
              02 · 统一控制与身份中枢
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="588" y="30">
              03 · 云端受控运行与账本
            </text>

            <rect fill="var(--color-surface)" height="256" rx="12" stroke="var(--color-border-strong)" strokeWidth="1" width="212" x="26" y="48" />
            <rect fill="var(--color-surface-secondary)" height="42" rx="11" width="210" x="27" y="49" />
            <line stroke="var(--color-border)" strokeWidth="1" x1="26" x2="238" y1="91" y2="91" />
            <circle cx="46" cy="70" fill="var(--color-text)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="58" y="75">
              本地设备与开发工具
            </text>

            <rect fill="var(--color-surface-secondary)" height="54" rx="8" stroke="var(--color-border)" strokeWidth="1" width="184" x="40" y="106" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="54" y="128">
              OPL App 与 OPL Link
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="54" y="147">
              桌面 · 平板与网页跨设备工作台
            </text>

            <rect fill="var(--color-surface-secondary)" height="54" rx="8" stroke="var(--color-border)" strokeWidth="1" width="184" x="40" y="170" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="54" y="192">
              命令行与本地智能体
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="54" y="211">
              CLI · IDE 插件 · 自动化脚本
            </text>

            <rect fill="var(--color-background-primary-soft)" height="54" rx="8" stroke="var(--color-border-info)" strokeWidth="1" width="184" x="40" y="234" />
            <text fill="var(--action)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="54" y="256">
              按设备签发独立凭据
            </text>
            <text fill="var(--color-text-secondary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="54" y="275">
              随时在线查看与一键撤销
            </text>

            <line markerEnd="url(#opl-arrow-blue)" stroke="var(--action)" strokeWidth="1.5" x1="244" x2="294" y1="176" y2="176" />
            <rect fill="var(--color-surface)" height="22" rx="11" stroke="var(--color-border-info)" strokeWidth="1" width="52" x="244" y="145" />
            <text fill="var(--action)" fontFamily="var(--font-mono)" fontSize="13" fontWeight="500" textAnchor="middle" x="270" y="160">
              TLS
            </text>

            <rect fill="var(--color-surface)" height="256" rx="12" stroke="var(--action)" strokeWidth="1.5" width="224" x="302" y="48" />
            <rect fill="var(--color-background-primary-soft)" height="44" rx="11" width="221" x="303.5" y="49.5" />
            <line stroke="var(--color-border-info)" strokeWidth="1" x1="302" x2="526" y1="94" y2="94" />
            <circle cx="323" cy="72" fill="var(--action)" r="4.5" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="15" fontWeight="700" x="336" y="77">
              OPL Cloud 统一控制台
            </text>

            <rect fill="var(--color-surface-secondary)" height="54" rx="8" stroke="var(--color-border)" strokeWidth="1" width="196" x="316" y="108" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="330" y="130">
              统一身份与免密鉴权
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="330" y="149">
              邮箱密码 · WebAuthn Passkey
            </text>

            <rect fill="var(--color-surface-secondary)" height="54" rx="8" stroke="var(--color-border)" strokeWidth="1" width="196" x="316" y="172" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="330" y="194">
              环境编排与平滑演进
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="330" y="213">
              按需启停 · 应用与智能体切换
            </text>

            <rect fill="var(--color-surface-secondary)" height="54" rx="8" stroke="var(--color-border)" strokeWidth="1" width="196" x="316" y="236" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" x="330" y="258">
              配额策略与实时对账
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="330" y="277">
              密钥限流 · 同账本统一结算
            </text>

            <line markerEnd="url(#opl-arrow-blue)" stroke="var(--action)" strokeWidth="1.5" x1="532" x2="580" y1="176" y2="176" />
            <path
              d="M 544 176 Q 558 176 558 162 L 558 100 Q 558 86 572 86 L 580 86"
              fill="none"
              markerEnd="url(#opl-arrow-blue)"
              stroke="var(--action)"
              strokeWidth="1.5"
            />
            <path
              d="M 544 176 Q 558 176 558 190 L 558 252 Q 558 266 572 266 L 580 266"
              fill="none"
              markerEnd="url(#opl-arrow-ink)"
              stroke="var(--color-text-tertiary)"
              strokeDasharray="3 3"
              strokeWidth="1.4"
            />

            <rect fill="var(--color-surface)" height="76" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="266" x="588" y="48" />
            <circle cx="608" cy="74" fill="var(--green)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="620" y="79">
              在线工作空间
            </text>
            <rect fill="var(--color-background-success-soft)" height="22" rx="11" stroke="var(--color-border-success)" strokeWidth="1" width="60" x="780" y="62" />
            <text fill="var(--color-text-success)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" textAnchor="middle" x="810" y="77">
              已隔离
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="608" y="105">
              独立计算与持久化存储 · 关机热保留
            </text>

            <rect fill="var(--color-surface)" height="76" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="266" x="588" y="138" />
            <circle cx="608" cy="164" fill="var(--action)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="620" y="169">
              OPL Gateway 网关
            </text>
            <rect fill="var(--color-background-primary-soft)" height="22" rx="11" stroke="var(--color-border-info)" strokeWidth="1" width="60" x="780" y="152" />
            <text fill="var(--action)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" textAnchor="middle" x="810" y="167">
              硬限流
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="608" y="195">
              多模型统一接入 · 速率与预算配额管控
            </text>

            <rect fill="var(--color-surface)" height="76" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="266" x="588" y="228" />
            <circle cx="608" cy="254" fill="var(--color-text)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="620" y="259">
              统一余额与消费台账
            </text>
            <rect fill="var(--color-surface-tertiary)" height="22" rx="11" stroke="var(--color-border-strong)" strokeWidth="1" width="60" x="780" y="242" />
            <text fill="var(--color-text-secondary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="600" textAnchor="middle" x="810" y="257">
              可核验
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="608" y="285">
              逐笔调用成本、余额流水与订阅续费管理
            </text>
          </svg>

          <svg
            aria-hidden="true"
            className="blueprint-svg blueprint-svg--mobile"
            viewBox="0 0 340 468"
            xmlns="http://www.w3.org/2000/svg"
          >
            <defs>
              <marker
                id="opl-arrow-blue-m"
                markerHeight="8"
                markerUnits="userSpaceOnUse"
                markerWidth="8"
                orient="auto"
                refX="6.5"
                refY="4"
                viewBox="0 0 8 8"
              >
                <path d="M 1.5 1 L 6.5 4 L 1.5 7" fill="none" stroke="var(--action)" strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.4" />
              </marker>
            </defs>

            <rect fill="var(--color-surface)" height="84" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="312" x="14" y="12" />
            <circle cx="32" cy="38" fill="var(--color-text)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="44" y="43">
              01 · 本地设备与开发工具
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="32" y="66">
              OPL App · OPL Link（手机 / 平板 / 网页）· CLI
            </text>
            <text fill="var(--action)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="500" x="32" y="84">
              按设备签发独立凭据，随时可撤销
            </text>

            <line markerEnd="url(#opl-arrow-blue-m)" stroke="var(--action)" strokeWidth="1.5" x1="170" x2="170" y1="102" y2="128" />

            <rect fill="var(--color-background-primary-soft)" height="94" rx="10" stroke="var(--action)" strokeWidth="1.5" width="312" x="14" y="134" />
            <circle cx="32" cy="160" fill="var(--action)" r="4.5" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="15" fontWeight="700" x="44" y="165">
              02 · OPL Cloud 统一控制台
            </text>
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="500" x="32" y="190">
              Passkey 免密鉴权 · 工作空间编排与热切换
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="32" y="211">
              统一 API 密钥配额策略与实时资金台账
            </text>

            <line markerEnd="url(#opl-arrow-blue-m)" stroke="var(--action)" strokeWidth="1.5" x1="170" x2="170" y1="234" y2="260" />

            <rect fill="var(--color-surface)" height="60" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="312" x="14" y="266" />
            <circle cx="32" cy="289" fill="var(--green)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="44" y="294">
              在线工作空间
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="32" y="314">
              独立计算与持久化存储 · 关机热保留数据
            </text>

            <rect fill="var(--color-surface)" height="60" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="312" x="14" y="334" />
            <circle cx="32" cy="357" fill="var(--action)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="44" y="362">
              OPL Gateway 网关
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="32" y="382">
              多模型统一接入 · 独立速率与预算硬限流
            </text>

            <rect fill="var(--color-surface)" height="60" rx="10" stroke="var(--color-border-strong)" strokeWidth="1" width="312" x="14" y="402" />
            <circle cx="32" cy="425" fill="var(--color-text)" r="4" />
            <text fill="var(--color-text)" fontFamily="var(--font-sans)" fontSize="14" fontWeight="600" x="44" y="430">
              统一余额与消费台账
            </text>
            <text fill="var(--color-text-tertiary)" fontFamily="var(--font-sans)" fontSize="13" fontWeight="400" x="32" y="450">
              同账本实时对账 · 逐笔调用与订阅回执可查
            </text>
          </svg>
        </div>
      </div>
      <figcaption className="access-showcase__caption">
        桌面端、命令行与 OPL Link 跨设备工作台经 OPL Cloud 统一身份与配额中枢连接在线工作空间、OPL Gateway 与统一消费台账
      </figcaption>
    </figure>
  );
}
