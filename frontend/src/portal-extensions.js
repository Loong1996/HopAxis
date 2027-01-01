// Statically registered customer modules. All routes must also check ownership.
import guide from './assistant-steps.js'
import insights from './portal-insights.js'
export const subscriptionExtensions = [insights, guide]
import {customerUsage} from './logical-usage.js'
export const billingExtensions = [customerUsage]
import network from './customer-network.js'
export const supportExtensions = [network]
