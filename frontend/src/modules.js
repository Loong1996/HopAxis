import './renderer.js'
import access from './access.js'
import observe from './observe.js'
import sshInstalls from './ssh-installs.js'
import managementRelays from './management-relays.js'
import kernels from './kernels.js'
import nodePackages from './node-packages.js'
import managementTraffic from './management-traffic.js'
import logicalUsage from './logical-usage.js'
import hostOverview from './host-overview.js'
import managedWG from './managed-wg.js'
import streams from './stream-profiles.js'
import carrierTests from './observe-carriers.js'
import healthProbes from './health-probes.js'
import supportPack from './support-pack.js'
import hostProtection from './host-protection.js'
import siteEditor from './site-editor.js'
import botHub from './bot-hub.js'
import maintenance from './maintenance.js'
import updates from './updates.js'
import mergePanel from './merge-panel.js'
import database from './database.js'
import handoff from './handoff.js'
import externalServices from './external-service.js'
import notifications from './notifications.js'
import accounting from './accounting.js'
import memberRollout from './member-rollout.js'
import sources from './source-stats.js'
import bulletins from './bulletins.js'
import themes from './themes.js'
import targetPolicy from './target-policy.js'
import groups from './groups.js'
import forwardGroups from './forward-groups.js'
import apps from './apps.js'
import featureSwitches from './feature-switches.js'
import market from './market.js'
import accountLimits from './account-limits.js'
import commerce from './commerce.js'
import renewals from './renewals-admin.js'
import selfservice from './selfservice.js'
import metered from './metered.js'
import staff from './staff.js'
import payments from './payments.js'
import {world, dns} from './fleet.js'
import assistant from './assistant.js'
import plugins from './plugins.js'
import statusboard from './statusboard.js'
import pools from './pools.js'
import {securityRecords, secureChannels} from './security-records.js'
import dispatchQuota from './dispatch-quota.js'

// Only explicitly linked modules can register interface actions.
export const modules = [
  access,
  world,
  groups,
  forwardGroups,
  targetPolicy,
  memberRollout,
  pools,
  dispatchQuota,
  dns,
  notifications,
  managementTraffic,
  secureChannels,
  securityRecords,
  hostOverview,
  logicalUsage,
  managedWG,
  streams,
  carrierTests,
  healthProbes,
  supportPack,
  hostProtection,
  siteEditor,
  botHub,
  maintenance,
  sshInstalls,
  nodePackages,
  managementRelays,
  kernels,
  updates,
  externalServices,
  mergePanel,
  handoff,
  database,
  statusboard,
  sources,
  apps,
  featureSwitches,
  market,
  assistant,
  plugins,
  themes,
  commerce,
  bulletins,
  accounting,
  accountLimits,
  selfservice,
  renewals,
  metered,
  payments,
  staff,
  observe,
]
export const moduleById = new Map(modules.map(m => [m.id, m]))
