package main

const panelHTML = `<!DOCTYPE html>
<html lang="bn"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>SIP Admin Panel</title>
<script src="https://unpkg.com/vue@3/dist/vue.global.prod.js"></script>
<style>
:root{--primary:#D9345E;--on-primary:#fff;--surface:#FFF8FA;--card:#fff;--outline:#F0C9D6;--text:#2B1220;--muted:#8A5A6B;--ok:#1B7A43;--okbg:#E2F5E9}
*{box-sizing:border-box;font-family:Roboto,system-ui,sans-serif;-webkit-tap-highlight-color:transparent}
body{margin:0;background:var(--surface);color:var(--text)}
.appbar{position:sticky;top:0;background:var(--primary);color:#fff;padding:16px 20px;font-size:20px;font-weight:600;box-shadow:0 2px 8px rgba(217,52,94,.35);z-index:5}
.wrap{max-width:680px;margin:auto;padding:16px}
.card{background:var(--card);border:1px solid var(--outline);border-radius:20px;padding:20px;margin:16px 0;box-shadow:0 1px 4px rgba(43,18,32,.06);animation:rise .35s ease both}
@keyframes rise{from{opacity:0;transform:translateY(10px)}to{opacity:1;transform:none}}
h2{margin:0 0 4px;font-size:17px}
small{color:var(--muted)}
.field{position:relative;margin:14px 0}
.field input{width:100%;padding:14px 16px;border:1.5px solid var(--outline);border-radius:14px;font-size:16px;background:#fff;outline:none;transition:border-color .2s}
.field input:focus{border-color:var(--primary)}
.btn{background:var(--primary);color:var(--on-primary);border:0;padding:13px 24px;border-radius:999px;font-size:15px;font-weight:600;cursor:pointer;transition:transform .15s,box-shadow .15s;box-shadow:0 2px 6px rgba(217,52,94,.35)}
.btn:active{transform:scale(.96)}
.btn.ghost{background:#fff;color:var(--primary);border:1.5px solid var(--primary);box-shadow:none;padding:7px 14px;font-size:13px}
.row{display:flex;justify-content:space-between;align-items:center;gap:8px;padding:12px 0;border-bottom:1px solid #FBE9EF;flex-wrap:wrap}
.chip{font-size:12px;font-weight:600;padding:4px 12px;border-radius:999px;background:#FDE3EC;color:var(--primary)}
.chip.ok{background:var(--okbg);color:var(--ok)}
.err{color:#C62828;min-height:20px;font-size:14px}
.stats{display:flex;gap:12px}
.stat{flex:1;text-align:center;background:#FFF0F5;border-radius:16px;padding:14px}
.stat b{font-size:24px;color:var(--primary);display:block}
.switch{position:relative;width:48px;height:28px;flex:none}
.switch input{opacity:0;width:0;height:0}
.track{position:absolute;inset:0;background:#E8B7C6;border-radius:999px;transition:.25s;cursor:pointer}
.track:before{content:"";position:absolute;width:22px;height:22px;left:3px;top:3px;background:#fff;border-radius:50%;transition:.25s;box-shadow:0 1px 3px rgba(0,0,0,.3)}
.switch input:checked + .track{background:var(--primary)}
.switch input:checked + .track:before{transform:translateX(20px)}
</style></head><body>
<div id="app">
<div class="appbar">SIP Admin Panel</div>
<div class="wrap">
<div v-if="!logged" class="card">
  <h2>Admin Login</h2><small>Sign in to manage your gateway</small>
  <div class="field"><input v-model="user" placeholder="Username" @keyup.enter="login"></div>
  <div class="field"><input type="password" v-model="pw" placeholder="Password" @keyup.enter="login"></div>
  <div class="err">{{lerr}}</div>
  <button class="btn" @click="login">Login</button>
</div>
<div v-else>
  <div class="card"><div class="stats">
    <div class="stat"><b>{{trunks.length}}</b><small>SIP Trunk</small></div>
    <div class="stat"><b>{{activeCalls}}</b><small>Active Call</small></div>
    <div class="stat"><b>{{users.length}}</b><small>Gateway User</small></div>
  </div></div>
  <div class="card">
    <h2>Live Active Calls</h2><small>Refreshing every 2 seconds</small>
    <div v-for="(c,i) in calls" :key="i" class="row">
      <div><b>{{c.user}} → {{c.dest}}</b><br><small>Trunk {{c.trunk||'-'}}</small></div>
      <span class="chip" :class="{ok:c.answered}">{{c.answered?fmtDur(c.duration_sec):'ringing'}}</span>
    </div>
    <small v-if="!calls.length">No active calls</small>
  </div>
  <div class="card">
    <h2>SIP Trunks</h2><small>Free SIP diye call jabe, per-SIP max call set koro</small>
    <div v-for="t in trunks" :key="t.id" class="row">
      <div><b>{{t.sip_user}}@{{t.sip_host}}</b><br><small>Max {{t.max_calls}} call · active {{t.active}}</small></div>
      <span class="chip" :class="{ok:t.registered}">{{t.enabled?(t.registered?'REGISTERED':'register hocche'):'off'}}</span>
      <label class="switch"><input type="checkbox" :checked="t.enabled" @change="trunkToggle(t.id)"><span class="track"></span></label>
      <button class="btn ghost" @click="trunkDel(t.id)">Delete</button>
    </div>
    <small v-if="!trunks.length">No SIP trunks yet, add one below</small>
    <div class="field"><input v-model="thost" placeholder="SIP host"></div>
    <div class="field"><input v-model="tuser" placeholder="SIP number / user"></div>
    <div class="field"><input type="password" v-model="tpass" placeholder="SIP password"></div>
    <div class="field"><input type="number" v-model.number="tmax" placeholder="Max concurrent calls" min="1" max="100"></div>
    <div class="err">{{terr}}</div>
    <button class="btn" @click="addTrunk">SIP Add Koro</button>
  </div>
  <div class="card">
    <h2>Gateway Users</h2><small>PortSIP/Groundwire e ei user/pass, caller ID trunk number</small>
    <div v-for="u in users" :key="u.username" class="row">
      <div><b>{{u.username}}</b><br>
      <small>Used {{fmtDur(u.used_seconds||0)}}<span v-if="u.max_minutes"> / {{u.max_minutes}} min limit</span><span v-else> · unlimited</span>
      <span v-if="u.max_concurrent"> · max {{u.max_concurrent}} call</span>
      <span v-if="u.registered_from"><br>Registered: {{u.registered_from}}</span></small>
      <div v-if="u.max_minutes" style="height:8px;background:#FDE3EC;border-radius:99px;margin-top:6px;min-width:180px">
        <div :style="{width:Math.min(100,(u.used_seconds||0)/(u.max_minutes*60)*100)+'%',height:'8px',background:'#D9345E',borderRadius:'99px'}"></div>
      </div></div>
      <span class="chip" :class="{ok:u.enabled}">{{u.enabled?'enabled':'disabled'}}</span>
      <label class="switch"><input type="checkbox" :checked="u.enabled" @change="userToggle(u.username)"><span class="track"></span></label>
      <button class="btn ghost" @click="editLimit(u)">Limit</button>
      <button class="btn ghost" @click="resetUsage(u.username)">Reset</button>
      <button class="btn ghost" @click="userDel(u.username)">Delete</button>
    </div>
    <small v-if="!users.length">No users yet</small>
    <div class="field"><input v-model="uname" placeholder="Username"></div>
    <div class="field"><input type="password" v-model="upass" placeholder="Password (min 6 characters)"></div>
    <div class="field"><input type="number" v-model.number="umaxmin" placeholder="Minute limit (0 = unlimited)" min="0"></div>
    <div class="field"><input type="number" v-model.number="umaxconc" placeholder="Max concurrent calls (0 = unlimited)" min="0"></div>
    <div class="err">{{uerr}}</div>
    <button class="btn" @click="addUser">User Banao</button>
  </div>
  <div class="card">
    <h2>Call History</h2><small>Shesh 50 call</small>
    <div v-for="(c,i) in cdr" :key="i" class="row">
      <div><b>{{c.user}} → {{c.dest}}</b><br><small>{{c.start}} · Trunk {{c.trunk||'-'}}</small></div>
      <span class="chip">{{fmtDur(c.duration_sec)}}</span>
    </div>
    <small v-if="!cdr.length">History khali</small>
  </div>
  <small>Server: 203.0.113.10 · Port: 14172 · UDP</small>
</div>
</div></div>
<script>
const {createApp} = Vue;
createApp({
data(){return{logged:false,user:'admin',pw:'',lerr:'',trunks:[],users:[],
 thost:'provider.example.com',tuser:'',tpass:'',tmax:2,terr:'',calls:[],cdr:[],
 uname:'',upass:'',umaxmin:0,umaxconc:0,uerr:'',timer:null}},
computed:{activeCalls(){return this.trunks.reduce((a,t)=>a+(t.active||0),0)}},
methods:{
 async api(path,opts){
   const r=await fetch(path,Object.assign({headers:{'Content-Type':'application/json','X-Panel-Request':'1'}},opts||{}));
   return {status:r.status,data:await r.json().catch(()=>({}))};
 },
 async login(){
   const r=await this.api('/api/login',{method:'POST',body:JSON.stringify({username:this.user,password:this.pw})});
   if(r.data.ok)this.show();else this.lerr=r.data.error||'Login failed';
 },
 show(){this.logged=true;this.refresh();this.timer=setInterval(this.refresh,2000)},
 async refresh(){
   const r=await this.api('/api/status');
   if(r.status===401){this.logged=false;clearInterval(this.timer);return}
   this.trunks=r.data.trunks||[];this.users=r.data.users||[];this.calls=r.data.active_calls||[];this.cdr=r.data.cdr||[];
 },
 async addTrunk(){
   const r=await this.api('/api/trunks',{method:'POST',body:JSON.stringify({sip_host:this.thost,sip_user:this.tuser,sip_pass:this.tpass,max_calls:this.tmax||2})});
   this.terr=r.data.ok?'':(r.data.error||'Failed');
   if(r.data.ok){this.tuser='';this.tpass='';this.refresh()}
 },
 async addUser(){
   const r=await this.api('/api/users',{method:'POST',body:JSON.stringify({username:this.uname,password:this.upass,max_minutes:this.umaxmin||0,max_concurrent:this.umaxconc||0})});
   this.uerr=r.data.ok?'':(r.data.error||'Failed');
   if(r.data.ok){this.uname='';this.upass='';this.refresh()}
 },
 async trunkToggle(id){await this.api('/api/trunks/'+id+'/toggle',{method:'POST'});this.refresh()},
 async trunkDel(id){if(confirm('SIP delete korba?')){await this.api('/api/trunks/'+id,{method:'DELETE'});this.refresh()}},
 fmtDur(s){s=s||0;const m=Math.floor(s/60),x=s%60;return m+'m '+String(x).padStart(2,'0')+'s'},
 async editLimit(u){
   const min=prompt(u.username+' minute limit (0=unlimited)',u.max_minutes||0);
   if(min===null)return;
   const conc=prompt(u.username+' max concurrent calls (0=unlimited)',u.max_concurrent||0);
   if(conc===null)return;
   await this.api('/api/users/'+u.username+'/limit',{method:'POST',body:JSON.stringify({max_minutes:parseInt(min)||0,max_concurrent:parseInt(conc)||0})});
   this.refresh();
 },
 async resetUsage(n){if(confirm(n+' usage reset korba?')){await this.api('/api/users/'+n+'/reset-usage',{method:'POST'});this.refresh()}},
 async userToggle(n){await this.api('/api/users/'+n+'/toggle',{method:'POST'});this.refresh()},
 async userDel(n){if(confirm('User delete korba?')){await this.api('/api/users/'+n,{method:'DELETE'});this.refresh()}}
},
mounted(){this.api('/api/status').then(r=>{if(r.status===200)this.show()})}
}).mount('#app');
</script></body></html>
`
