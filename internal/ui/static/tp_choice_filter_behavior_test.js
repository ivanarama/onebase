const assert=require('node:assert/strict');
const fs=require('node:fs');
const test=require('node:test');
const vm=require('node:vm');
const ui=fs.readFileSync('static/ui.js','utf8');
const managed=fs.readFileSync('static/managed.js','utf8');
function deferred(){let resolve;const promise=new Promise(r=>resolve=r);return {promise,resolve};}
function response(allowed){return {ok:true,json:async()=>({items:[],selected_allowed:allowed})};}
function runtime(rows,fetchImpl){
 const globalControl={value:'global-a'};
 const form={elements:{namedItem(name){return name==='Направление'?globalControl:null;}}};
 function node(){const attrs={};const el={style:{},children:[],listeners:{},parentElement:null,options:[],value:'',getAttribute(k){return attrs[k]??null;},setAttribute(k,v){attrs[k]=String(v);},removeAttribute(k){delete attrs[k];},closest(){return form;},attrs,appendChild(child){this.children.push(child);this.options.push(child);child.parentElement=this;return child;},remove(){if(this.parentElement)this.parentElement.children=this.parentElement.children.filter(c=>c!==this);},addEventListener(type,fn){this.listeners[type]=fn;},removeEventListener(){},focus(){},select(){},querySelectorAll(){return [];},getBoundingClientRect(){return {left:0,bottom:0,width:120};}};return el;}
 const document={body:node(),removeEventListener(){},createElement:node,getElementsByName(){return [];},querySelectorAll(){return [];},addEventListener(){},getElementById(){return null;}};
 const window={fetch:fetchImpl,_obGridViews:[],obSetManagedFormDirty(){window.dirty=true;}};
 const sandbox={window,document,setTimeout,clearTimeout,fetch:fetchImpl,Promise,WeakMap,JSON,Array,Object,String,Error,encodeURIComponent,obReady(){}};
 vm.createContext(sandbox);
 vm.runInContext(ui.slice(ui.indexOf('function obRefFilterValues(sel)'),ui.indexOf('function openRefPicker(selOrId)')),sandbox);
 vm.runInContext(managed.slice(managed.indexOf('// BEGIN onebase-tp-choice-refresh'),managed.indexOf('// END onebase-tp-choice-refresh')),sandbox);
 const context=JSON.stringify({form_entity:'Заявка',form:'Объекта',element:'Строки.local',table_part:'Строки',sources:{'Строки.Направление':'Направление'}});
 const div=node();
 const grid={dataView:{getItems(){return rows;}},columns:[{field:'Выбор',refEntity:'Цель',choiceContext:context}],grid:{invalidate(){},render(){}},div,tpName:'Строки'};
 window._obGridViews.push(grid);
 return {window,grid,rows,globalControl,form,context,sandbox};
}
test('row-local picker snapshots take each edited row, plus its form row id',()=>{
 const env=runtime([{Направление:'a',Выбор:'x'},{Направление:'b',Выбор:'y'}],()=>{});
 const carrier=env.window.obTPChoiceCarrier(env.context,env.rows[1],1,env.form,'Выбор','Цель','');
 const snapshot=env.window.obRefChoiceSnapshot(carrier),query=new URLSearchParams(snapshot.query);
 assert.equal(query.get('element'),'Строки.local');assert.equal(query.get('row_id'),'1');
 assert.deepEqual(JSON.parse(query.get('sources')),{'Строки.Направление':'b'});assert.equal(query.get('selected_id'),'y');
 const ctx=JSON.parse(env.context);ctx.sources={'Объект.Направление':'Направление'};
 const global=env.window.obTPChoiceCarrier(JSON.stringify(ctx),env.rows[1],1,env.form,'Выбор','Цель','');
 assert.deepEqual(JSON.parse(new URLSearchParams(env.window.obRefChoiceSnapshot(global).query).get('sources')),{'Объект.Направление':'global-a'});
});
test('refresh clears only the rejected row and keeps allowed off-page values',async()=>{
 const calls=[];const env=runtime([{Направление:'a',Выбор:'a-pick'},{Направление:'b',Выбор:'b-pick'}],url=>{calls.push(url);return Promise.resolve(response(url.includes('row_id=1')));});
 await env.window.obRefreshTPChoiceFilters();
 assert.equal(env.rows[0].Выбор,'');assert.equal(env.rows[1].Выбор,'b-pick');assert.equal(env.window.dirty,true);
 assert(calls.some(url=>url.includes('row_id=0'))&&calls.some(url=>url.includes('row_id=1')));
});
test('ABA source changes reject stale replies and removed rows cannot be mutated',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const a=env.window.obRefreshTPChoiceFilters();env.rows[0].Направление='b';const b=env.window.obRefreshTPChoiceFilters();env.rows[0].Направление='a';const again=env.window.obRefreshTPChoiceFilters();
 pending[2].resolve(response(true));await again;pending[0].resolve(response(false));pending[1].resolve(response(false));await Promise.all([a,b]);assert.equal(env.rows[0].Выбор,'keep');
 env.rows[0].Направление='c';const removed=env.rows[0],job=env.window.obRefreshTPChoiceFilters();env.rows.length=0;pending[3].resolve(response(false));await job;assert.equal(removed.Выбор,'keep');
});
test('failed requests preserve references and show an error without a fallback',async()=>{
 const env=runtime([{Направление:'a',Выбор:'keep'}],async()=>({ok:false,status:500}));await env.window.obRefreshTPChoiceFilters();
 assert.equal(env.rows[0].Выбор,'keep');assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');
});

for (const acrossRows of [false,true]) {
 for (const failedFirst of [false,true]) {
  test(`choice errors stay scoped to their cell (${acrossRows?'rows':'columns'}, failure ${failedFirst?'first':'last'})`,async()=>{
   const pending=[];
   const rows=acrossRows?[{Направление:'a',Выбор:'keep-a'},{Направление:'b',Выбор:'keep-b'}]:[{Направление:'a',Выбор:'keep-a',Другой:'keep-b'}];
   const env=runtime(rows,()=>{const p=deferred();pending.push(p);return p.promise;});
   if(!acrossRows)env.grid.columns.push({field:'Другой',refEntity:'Цель',choiceContext:JSON.stringify({...JSON.parse(env.context),element:'Строки.other'})});
   const initial=env.window.obRefreshTPChoiceFilters();assert.equal(pending.length,2);
   if(failedFirst){pending[0].resolve({ok:false,status:500});await new Promise(setImmediate);assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');pending[1].resolve(response(true));}
   else{pending[1].resolve(response(true));await new Promise(setImmediate);pending[0].resolve({ok:false,status:500});}
   await initial;
   assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1','another successful cell cannot hide this failure');
   assert.equal(rows[0].Выбор,'keep-a');assert.equal(acrossRows?rows[1].Выбор:rows[0].Другой,'keep-b');
   const retry=env.window.obRefreshTPChoiceFilters();assert.equal(pending.length,3,'only the failed cell needs another request');
   assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1','keep the error while its retry is pending');
   pending[2].resolve(response(true));await retry;
   assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined,'clear the indicator after all failed cells recover');
  });
 }
}

test('removing a failed row removes its error from the live grid',async()=>{
 const env=runtime([{Направление:'a',Выбор:'keep'}],async()=>({ok:false,status:500}));
 await env.window.obRefreshTPChoiceFilters();assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');
 env.rows.length=0;await env.window.obRefreshTPChoiceFilters();
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);
});

test('a late failed request cannot mark a deleted row as an error',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const removed=env.rows[0],job=env.window.obRefreshTPChoiceFilters();env.rows.length=0;
 pending[0].resolve({ok:false,status:500});await job;
 assert.equal(removed.Выбор,'keep');assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);
});

test('a failed stale source is rechecked instead of marking the current source',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const job=env.window.obRefreshTPChoiceFilters();env.rows[0].Направление='b';pending[0].resolve({ok:false,status:500});
 await new Promise(setImmediate);assert.equal(pending.length,2,'refresh the current source after a stale failure');
 pending[1].resolve(response(true));await job;
 assert.equal(env.rows[0].Выбор,'keep');assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);
});

test('late success cannot clear a newer failure of the same cell',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const old=env.window.obRefreshTPChoiceFilters();env.rows[0].Направление='b';const current=env.window.obRefreshTPChoiceFilters();
 pending[1].resolve({ok:false,status:500});await current;pending[0].resolve(response(true));await old;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');
 const retry=env.window.obRefreshTPChoiceFilters();pending[2].resolve(response(true));await retry;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);assert.equal(env.rows[0].Выбор,'keep');
});

test('returning to a previously successful source rechecks an unresolved failure',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const first=env.window.obRefreshTPChoiceFilters();pending[0].resolve(response(true));await first;
 env.rows[0].Направление='b';const failed=env.window.obRefreshTPChoiceFilters();pending[1].resolve({ok:false,status:500});await failed;
 env.rows[0].Направление='a';const retry=env.window.obRefreshTPChoiceFilters();
 assert.equal(pending.length,3,'the old successful cache cannot finish a newer failed validation');
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');pending[2].resolve(response(true));await retry;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);assert.equal(env.rows[0].Выбор,'keep');
});

test('recovering one of several failed cells keeps the other current error visible',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep-a',Другой:'keep-b'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 env.grid.columns.push({field:'Другой',refEntity:'Цель',choiceContext:JSON.stringify({...JSON.parse(env.context),element:'Строки.other'})});
 const failed=env.window.obRefreshTPChoiceFilters();pending[0].resolve({ok:false,status:500});pending[1].resolve({ok:false,status:500});await failed;
 const partial=env.window.obRefreshTPChoiceFilters();pending[2].resolve(response(true));pending[3].resolve({ok:false,status:500});await partial;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');
 const recovered=env.window.obRefreshTPChoiceFilters();assert.equal(pending.length,5);pending[4].resolve(response(true));await recovered;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],undefined);assert.equal(env.rows[0].Выбор,'keep-a');assert.equal(env.rows[0].Другой,'keep-b');
});

test('placements remain independent even when their row object is shared',async()=>{
 const pending=[],env=runtime([{Направление:'a',Выбор:'keep'}],()=>{const p=deferred();pending.push(p);return p.promise;});
 const other={...env.grid,div:env.sandbox.document.createElement('div'),columns:[{...env.grid.columns[0],choiceContext:JSON.stringify({...JSON.parse(env.context),element:'Строки.other'})}]};
 env.window._obGridViews.push(other);
 const job=env.window.obRefreshTPChoiceFilters();assert.equal(pending.length,2);
 pending[0].resolve({ok:false,status:500});pending[1].resolve(response(true));await job;
 assert.equal(env.grid.div.attrs['data-ob-choice-error'],'1');assert.equal(other.div.attrs['data-ob-choice-error'],undefined);
});

test('the grid reference editor sends row context and never falls back to another row cache',async()=>{
 const calls=[],picked=[];
 const env=runtime([{Направление:'a',Выбор:''},{Направление:'b',Выбор:'b-old'}],url=>{calls.push(url);return Promise.resolve({ok:true,json:async()=>({items:[]})});});
 env.window.openRefPicker=select=>picked.push(select);
 const editorStart=managed.indexOf('  function refId('),editorEnd=managed.indexOf('  function ObNumberEditor(',editorStart);
 vm.runInContext(managed.slice(editorStart,editorEnd),env.sandbox);
 const container=env.sandbox.document.createElement('div');
 const column={field:'Выбор',refEntity:'Цель',choiceContext:env.context};
 const args={row:1,item:env.rows[1],column,container,commitChanges(){},cancelChanges(){},grid:{getOptions(){return {};}}};
 const editor=new env.sandbox.ObRefEditor('Выбор',[{id:'foreign',_label:'Чужая строка'}],args);
 editor.loadValue(args.item);await new Promise(setImmediate);
 const query=new URLSearchParams(calls[0].split('?')[1]);
 assert.equal(query.get('row_id'),'1');assert.deepEqual(JSON.parse(query.get('sources')),{'Строки.Направление':'b'});
 const wrapper=container.children[0],input=wrapper.children[0];
 input.listeners.keydown({key:'ArrowDown',preventDefault(){},stopPropagation(){}});
 const list=env.sandbox.document.body.children[0];assert.equal(list.children.length,1);assert.match(list.children[0].textContent,/Ничего не найдено/);
 wrapper.children[1].listeners.click({preventDefault(){},stopPropagation(){}});assert.equal(picked.length,1);
 assert.equal(picked[0].getAttribute('data-ref-choice-context'),env.context);
 assert.equal(picked[0].getAttribute('data-ref-row-id'),'1');assert.strictEqual(picked[0]._obChoiceRow,args.item);
 editor.destroy();
});

test('TP snapshots read the submitted source copy for global and row-local fields', () => {
 const env=runtime([],()=>{});
 const hidden={value:'hidden-copy',matches(selector){assert.equal(selector,':disabled');return true;}};
 const mirror={value:'readonly-mirror',type:'hidden'};
 const visible={value:'visible-copy',tagName:'SELECT'};
 let copies=[hidden,mirror];
 const names=[];
 env.form.elements.namedItem=name=>{names.push(name);return copies;};
 function sources(context,row){
  const carrier=row===null?env.sandbox.document.createElement('select'):
   env.window.obTPChoiceCarrier(JSON.stringify(context),row,2,env.form,'Выбор','Цель','');
  if(row===null){carrier.form=env.form;carrier.name='tp.Строки.2.Выбор';carrier.setAttribute('data-ref-choice-context',JSON.stringify(context));carrier.setAttribute('data-ref-row-id','2');}
  return JSON.parse(new URLSearchParams(env.window.obRefChoiceSnapshot(carrier).query).get('sources'));
 }
 const global={form_entity:'Заявка',form:'Объекта',element:'Строки.global',table_part:'Строки',sources:{'Объект.Направление':'Направление'}};
 assert.deepEqual(sources(global,{}),{'Объект.Направление':'readonly-mirror'});
 copies=[hidden,visible];
 assert.deepEqual(sources(global,{}),{'Объект.Направление':'visible-copy'});
 const local={...global,element:'Строки.local',sources:{'Строки.Направление':'Направление'}};
 assert.deepEqual(sources(local,null),{'Строки.Направление':'visible-copy'});
 assert.equal(names.at(-1),'tp.Строки.2.Направление');
 assert.deepEqual(sources(local,{направление:'grid-row'}),{'Строки.Направление':'grid-row'});
});

// choice_row_style (#2366): оформление варианта доходит до списка ячейки-ссылки
// и до окна подбора — и у предзагруженных вариантов, и у строк серверного поиска.
test('the grid reference editor keeps choice_row_style for preloaded, searched and picker options',async()=>{
 const server={items:[{id:'srv',_label:'Сервер','\u0000ref_style':'color:#b91c1c','\u0000ref_style_bg':'#fee2e2'}]};
 const env=runtime([{Выбор:''}],()=>Promise.resolve({ok:true,json:async()=>server}));
 const picked=[];env.window.openRefPicker=select=>picked.push(select);
 const editorStart=managed.indexOf('  function refId('),editorEnd=managed.indexOf('  function ObNumberEditor(',editorStart);
 vm.runInContext(managed.slice(editorStart,editorEnd),env.sandbox);
 const container=env.sandbox.document.createElement('div');
 const column={field:'Выбор',refEntity:'Цель'};
 const args={row:0,item:env.rows[0],column,container,commitChanges(){},cancelChanges(){},grid:{getOptions(){return {};}}};
 const editor=new env.sandbox.ObRefEditor('Выбор',[{id:'pre',_label:'Предзагрузка','\u0000ref_style':'font-weight:600','\u0000ref_style_bg':'#fef9c3'}],args);
 editor.loadValue(args.item);await new Promise(setImmediate);
 const wrapper=container.children[0],input=wrapper.children[0];
 // 1) предзагруженный вариант в быстром списке
 input.listeners.keydown({key:'ArrowDown',preventDefault(){},stopPropagation(){}});
 let list=env.sandbox.document.body.children[0];
 const pre=list.children.find(el=>/Предзагрузка/.test(el.textContent));
 assert.ok(pre,'предзагруженный вариант в списке');
 assert.match(pre.style.cssText,/font-weight:600/);assert.equal(pre.getAttribute('data-ob-bg'),'#fef9c3');
 // 2) строка серверного поиска
 input.value='Серв';input.listeners.input({});
 await new Promise(r=>setTimeout(r,250));await new Promise(setImmediate);
 list=env.sandbox.document.body.children[env.sandbox.document.body.children.length-1];
 const srv=list.children.find(el=>/Сервер/.test(el.textContent));
 assert.ok(srv,'строка серверного поиска в списке');
 assert.match(srv.style.cssText,/color:#b91c1c/);assert.equal(srv.getAttribute('data-ob-bg'),'#fee2e2');
 // 3) варианты, переданные в окно подбора из ячейки
 input.value='';input.listeners.input({});
 wrapper.children[1].listeners.click({preventDefault(){},stopPropagation(){}});
 assert.equal(picked.length,1);
 const opt=picked[0].options.find(o=>o.value==='pre');
 assert.ok(opt,'вариант передан в окно подбора');assert.match(opt.getAttribute('style')||'',/font-weight:600/);
 editor.destroy();
});

test('picker choice keeps styling in subsequent grid input',()=>{
 const env=runtime([{Выбор:''}],()=>Promise.resolve({ok:true,json:async()=>({items:[]})}));
 let picker;
 env.window.openRefPicker=select=>{ picker=select; };
 const editorStart=managed.indexOf('  function refId('),editorEnd=managed.indexOf('  function ObNumberEditor(',editorStart);
 vm.runInContext(managed.slice(editorStart,editorEnd),env.sandbox);
 const container=env.sandbox.document.createElement('div'), remembered=[];
 const args={row:0,item:env.rows[0],column:{field:'Выбор',refEntity:'Цель'},container,commitChanges(){},cancelChanges(){},grid:{getOptions(){return {};}}};
 const editor=new env.sandbox.ObRefEditor('Выбор',remembered,args);
 const wrapper=container.children[0];
 wrapper.children[1].listeners.click({preventDefault(){},stopPropagation(){}});
 assert.ok(picker,'reference picker was opened by the cell');
 // A remote search item selected outside the initial page. Even if its
 // <option> retains all styling, the editor must also retain that styling.
 const remote=env.sandbox.document.createElement('option');
 remote.value='remote'; remote.textContent='Ограниченное направление';
 remote.setAttribute('style','color:rgb(250,0,0);background:rgb(255,255,0)');
 remote.setAttribute('data-ob-bg','rgb(255,255,0)');
 picker.appendChild(remote); picker.value=remote.value; picker.selectedIndex=0;
 picker.listeners.change();
 assert.equal(remembered.length,1);
 assert.equal(remembered[0].id,'remote');
 assert.match(remembered[0]['\u0000ref_style']||'',/color:rgb\(250,0,0\)/,'the row selected through the picker lost its style');
 assert.equal(remembered[0]['\u0000ref_style_bg'],'rgb(255,255,0)');
 editor.destroy();
});

function pickerDOM(env) {
  const doc=env.sandbox.document,create=doc.createElement,ids={};
  doc.createElement=()=>{
   const el=create();
   el.hasAttribute=k=>el.getAttribute(k)!==null;
   Object.defineProperty(el,'innerHTML',{set(){
    el.children=[];el.options=[];
    if(el.id==='_ref-picker-modal')for(const id of ['_rp-card','_rp-body','_rp-list','_rp-preview','_rp-status','_rp-search','_rp-cancel'])ids[id]=doc.createElement('div');
   }});
   el.querySelectorAll=()=>el.children.filter(c=>c.className==='_rp-item');
   Object.defineProperty(el,'isConnected',{get(){
    return !!el.parentElement && el.parentElement.children.includes(el) &&
      (el.parentElement===doc.body || el.parentElement.isConnected);
   }});
   el.dispatchEvent=()=>el.listeners.change?.();
   return el;
  };
  doc.getElementById=id=>doc.body.children.find(el=>el.id===id)||ids[id]||null;
  env.sandbox.Event=class {};
  env.sandbox.setTimeout=()=>0;
  vm.runInContext(ui.slice(ui.indexOf('function openRefPicker(selOrId)'),ui.indexOf('\nfunction openRefCurrent(')),env.sandbox);
  return ids;
}

for (const existing of [false,true]) {
 test(`reference picker transfers server styling into its selected option (existing=${existing})`,async()=>{
  const css='color:rgb(250,0,0);background:rgb(255,255,0)',bg='rgb(255,255,0)';
  const raw='position:fixed;<img src=x onerror=alert(1)>\nПамятка';
  let server={preview:'_style',items:[{id:'remote',_label:'Ограниченное направление',_style:raw,_style_bg:'url(/ordinary)','\u0000ref_style':css,'\u0000ref_style_bg':bg}]};
  const env=runtime([],()=>Promise.resolve({ok:true,json:async()=>server}));
  const ids=pickerDOM(env),doc=env.sandbox.document;
  const sel=doc.createElement('select');sel.setAttribute('data-ref-entity','Направления');
  doc.body.appendChild(sel);
  if(existing){const opt=doc.createElement('option');opt.value='remote';opt.text='Старая подпись';sel.appendChild(opt);}
  async function select(){
   env.sandbox.openRefPicker(sel);await new Promise(setImmediate);
   const item=ids['_rp-list'].children.find(c=>c.getAttribute('data-id')==='remote');
   assert.ok(item,'server search row rendered');
   assert.ok(!item.style.cssText.includes('position:fixed'),'ordinary data must never become CSS');
   assert.equal(ids['_rp-preview'].textContent,raw,'preview uses the exact ordinary text through textContent');
   ids['_rp-list'].listeners.click({target:{closest(){return item;}}});
   assert.equal(sel.value,'remote');
   assert.equal(sel.options.length,1,'reuse an existing option without duplicates');
   return sel.options[0];
  }
  let opt=await select();
  assert.equal(opt.getAttribute('style'),css,'only the supplied CSS survives active-row highlighting');
  assert.equal(opt.getAttribute('data-ob-bg'),bg);
  server={preview:'_style_bg',items:[{id:'remote',_label:'Без оформления',_style:'position:fixed',_style_bg:raw}]};
  opt=await select();
  assert.equal(opt.getAttribute('style'),null,'a new unstyled result clears a stale style');
  assert.equal(opt.getAttribute('data-ob-bg'),null);
 });
}

for (const styled of [false,true]) {
 test(`grid search separates ordinary style fields from computed CSS (${styled})`,async()=>{
  const raw='position:fixed;inset:0;<img src=x onerror=alert(1)>',css='color:red';
  const row={id:'raw',_label:'Данные',_style:raw,_style_bg:'url(/ordinary)'};
  if(styled){row['\u0000ref_style']=css;row['\u0000ref_style_bg']='#fef9c3';}
  const env=runtime([{Выбор:''}],()=>Promise.resolve({ok:true,json:async()=>({items:[row]})}));
  const start=managed.indexOf('  function refId('),end=managed.indexOf('  function ObNumberEditor(',start);
  vm.runInContext(managed.slice(start,end),env.sandbox);
  const container=env.sandbox.document.createElement('div');
  const args={row:0,item:env.rows[0],column:{field:'Выбор',refEntity:'Цель'},container,commitChanges(){},cancelChanges(){},grid:{getOptions(){return {};}}};
  const editor=new env.sandbox.ObRefEditor('Выбор',[],args);
  const input=container.children[0].children[0];input.value='Дан';input.listeners.input({});
  await new Promise(r=>setTimeout(r,250));await new Promise(setImmediate);
  const list=env.sandbox.document.body.children.at(-1),item=list.children.find(x=>x.textContent==='Данные');
  assert.ok(item,'actual reference editor rendered server search row');
  assert.ok(!item.style.cssText.includes('position:fixed'),'ordinary data must never become CSS');
  assert.equal(item.style.cssText.includes(';'+css),styled);
  assert.equal(item.getAttribute('data-ob-bg'),styled?'#fef9c3':null);
  editor.destroy();
 });
}

function gridPicker(filtered) {
  const calls=[];
  const env=runtime([{Выбор:'',Направление:'north'}],url=>{
    const pending=deferred();
    calls.push({url,...pending});
    return pending.promise;
  });
  const ids=pickerDOM(env);
  const {document,openRefPicker}=env.sandbox;
  env.window.openRefPicker=openRefPicker;
  vm.runInContext(managed.slice(managed.indexOf('  function refId('),managed.indexOf('  function ObNumberEditor(')),env.sandbox);
  const container=document.createElement('div');
  document.body.appendChild(container);
  const column={...env.grid.columns[0]};
  if (!filtered) delete column.choiceContext;
  const commits=[];
  const editor=new env.sandbox.ObRefEditor('Выбор',[],{
    column,container,item:env.rows[0],row:0,commitChanges(){commits.push(editor.getValue());}
  });
  const [input,button]=container.children[0].children;
  const event={key:'F4',preventDefault(){},stopPropagation(){}};
  if (filtered) input.listeners.keydown(event);
  else button.listeners.click(event);
  return {env,ids,calls,editor,commits};
}

async function reply(call,id,total=1) {
  call.resolve({ok:true,json:async()=>({items:[{id,_label:id}],total})});
  await new Promise(setImmediate);
}

for (const filtered of [false,true]) {
  test('grid picker loads server rows, searches and commits via '+(filtered?'F4 with choice_filter':'button'),async()=>{
    const {env,ids,calls,editor,commits}=gridPicker(filtered);
    if (filtered) assert.match(calls[0].url,/north/);
    await reply(calls[0],'first',60);
    const list=ids['_rp-list'],search=ids['_rp-search'];
    assert.equal(list.children[0]?.textContent,'first');
    assert.equal(ids['_rp-status'].textContent,'Показано 1 из 60');
    env.sandbox.setTimeout=fn=>fn();
    search.value='remote';
    search.listeners.input.call(search);
    assert.match(calls[1].url,/q=remote/);
    await reply(calls[1],'remote');
    assert.equal(ids['_rp-status'].textContent,'');
    list.listeners.click({target:{closest:()=>list.children[0]}});
    assert.deepEqual(commits,['remote']);
    assert.equal(env.window._rpTarget,null);
    editor.destroy();
  });
}

for (const action of ['cancel','destroy','filter change']) {
  test('grid picker ignores a late reply after '+action,async()=>{
    const {env,ids,calls,editor,commits}=gridPicker(true);
    if (action==='cancel') ids['_rp-cancel'].listeners.click();
    if (action==='destroy') editor.destroy();
    if (action==='filter change') env.rows[0].Направление='south';
    else assert.equal(env.window._rpTarget,null);
    await reply(calls[0],'late');
    assert.equal(ids['_rp-list'].querySelectorAll('._rp-item').length,0);
    assert.deepEqual(commits,[]);
    if (action!=='destroy') editor.destroy();
  });
}

test('ordinary select removed during a picker request stays detached',async()=>{
  const pending=deferred();
  const env=runtime([],()=>pending.promise);
  const ids=pickerDOM(env);
  const {document,openRefPicker}=env.sandbox;
  const sel=document.createElement('select');
  sel.setAttribute('data-ref-entity','Цель');
  document.body.appendChild(sel);
  openRefPicker(sel);
  sel.remove();
  await reply(pending,'late');
  assert.equal(ids['_rp-list'].querySelectorAll('._rp-item').length,0);
  ids['_rp-cancel'].listeners.click();
});
