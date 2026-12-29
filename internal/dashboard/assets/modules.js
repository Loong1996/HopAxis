import { observePage, observeActions, mountObserve } from './observe.js'
import maintenance from './maintenance.js'
import updates from './updates.js'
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
import apps from './apps.js'
import accountLimits from './account-limits.js'
import commerce from './commerce.js'
import renewals from './renewals-admin.js'
import selfservice from './selfservice.js'
import metered from './metered.js'
import staff from './staff.js'
import payments from './payments.js'
import {world,dns} from './fleet.js'
import assistant from './assistant.js'
import plugins from './plugins.js'
import statusboard from './statusboard.js'
import pools from './pools.js'
import dispatchQuota from './dispatch-quota.js'

// Only explicitly linked modules can register interface actions.
export const modules = [world,groups,targetPolicy,memberRollout,pools,dispatchQuota,dns,notifications,maintenance,updates,externalServices,handoff,statusboard,sources,apps,assistant,plugins,themes,commerce,bulletins,accounting,accountLimits,selfservice,renewals,metered,payments,staff,
  {id:'observe', label:'监控与测速', group:'运行与维护', icon:'gauge',view:observePage,actions:observeActions, mount:mountObserve},
]
export const moduleById = new Map(modules.map(m=>[m.id,m]))
