/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require baseclass';
'require rpc';

const statusRpc = rpc.declare({ object: 'opl-netfleet', method: 'status', nobatch: true });
const probeRpc = rpc.declare({ object: 'opl-netfleet', method: 'probe', nobatch: true });

return baseclass.extend({
  status: function() { return statusRpc(); },
  probe: function() { return probeRpc(); }
});
