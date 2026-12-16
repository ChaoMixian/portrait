import { Alert, Button, Chip, Description, EmptyState, ListBox, Modal, SearchField, Select, Spinner, Table, Tabs, Tooltip } from "@heroui/react";
import { Monitor, Plus, Puzzle, Settings2, Upload } from "lucide-react";
import { useRef, useState } from "react";
import { useI18n } from "../i18n";
import { errorMessage } from "../api";
import { plugins, pluginDescription, pluginName, type Deployment, type PluginPackage } from "../pluginApi";
import { installedPackage, isBuiltinPlugin, catalogPackage, updatePackage, usePluginResources, usePlugins } from "../plugins";
import { platformName, pluginStatus } from "../../../packages/plugin-ui/status";
import PluginFrame from "../components/PluginFrame";
import PluginSettings from "../components/PluginSettings";
import { useCompactLayout } from "../components/useCompactLayout";
import type { Snapshot } from "../types";

export default function PluginsPage({ snapshot, onNotify, onError }: { snapshot: Snapshot; onNotify: (message: string) => void; onError: (message: string) => void }) {
 const {locale}=useI18n();const zh=locale.startsWith("zh");const compact=useCompactLayout();
 const {catalog,error:catalogError,selected,refresh,open}=usePlugins();
 const {view,error:viewError}=usePluginResources();
 const [tab,setTab]=useState("installed");const [query,setQuery]=useState("");
 const [pending,setPending]=useState(false);const [installOpen,setInstallOpen]=useState(false);
 const [settings,setSettings]=useState<{pkg:PluginPackage;deployment:Deployment}|null>(null);
 const [devicePlugin,setDevicePlugin]=useState<string|null>(null);const [removing,setRemoving]=useState<Deployment|null>(null);
 const fileInput=useRef<HTMLInputElement>(null);
 const act=async(fn:()=>Promise<unknown>,success="")=>{setPending(true);try{await fn();await refresh();if(success)onNotify(success);}catch(e){onError(errorMessage(e));await refresh().catch(()=>{});}finally{setPending(false);}};
 const installed=catalog?.deployments.filter(d=>!d.removed)||[];
 const availableBuiltins=catalog?.builtins.filter(p=>!installed.some(d=>d.id===p.manifest.id))||[];
 const ids=tab==="installed"?installed.map(d=>d.id):Array.from(new Set(catalog?.packages.map(p=>p.manifest.id)||[])).filter(id=>!installed.some(d=>d.id===id));
 const rows=ids.map(id=>({id,d:installed.find(d=>d.id===id),pkg:installedPackage(catalog,id)||catalogPackage(catalog,id)})).filter(row=>{const needle=query.trim().toLowerCase();return !needle||[row.id,pluginName(row.pkg?.manifest,locale,row.id),pluginDescription(row.pkg?.manifest,locale)].join(" ").toLowerCase().includes(needle);});
 const current=installed.find(d=>d.id===selected);const currentPkg=selected?installedPackage(catalog,selected):undefined;
 const title=(id:string)=>pluginName((installedPackage(catalog,id)||catalogPackage(catalog,id))?.manifest,locale,id);
 const successfulInstall=zh?"插件已安装。":"Plugin installed.";
 const successfulUpdate=zh?"插件已更新。":"Plugin updated.";
 const versionLabel=(pkg?:PluginPackage)=>pkg?`${pkg.manifest.version} · ${zh?"构建":"Build"} ${pkg.manifest.build}`:"—";
 const showSettings=(pkg:PluginPackage,d:Deployment)=>setSettings({pkg,deployment:d});
 const summary=(id:string,d?:Deployment)=>{
  if(!d)return <Chip size="sm" variant="soft">{zh?"未安装":"Not installed"}</Chip>;
  if(!d.enabled)return <Chip size="sm" variant="soft">{zh?"已暂停":"Paused"}</Chip>;
  const observations=view?.nodes.map(n=>({n,i:n.instances.find(i=>i.plugin===id)}))||[];
  const running=observations.filter(({n,i})=>!n.error&&i?.state==="active").length;
  const unsupported=observations.filter(({n,i})=>!n.error&&i?.state==="unsupported").length;
  const needsAttention=observations.some(({n,i})=>!n.error&&(i?.state==="failed"||i?.state==="unavailable"));
  return <div className="flex flex-wrap items-center gap-2"><Chip size="sm" variant="soft" color={needsAttention?"warning":running?"success":"default"}>{needsAttention?(zh?"部分设备需处理":"Some devices need attention"):running?(zh?running+" 台运行":running+" running"):(zh?"同步中":"Syncing")}</Chip>{unsupported>0&&<span className="text-xs text-muted">{zh?unsupported+" 台不支持":unsupported+" unsupported"}</span>}</div>;
 };
 const emptyState=()=>{
  const searching=!!query.trim();
  const title=searching?(zh?"暂无匹配插件":"No matching plugins"):tab==="installed"&&availableBuiltins.length?(zh?"暂无已安装插件":"No plugins installed"):tab==="available"?(zh?"暂无可安装插件":"No plugins available"):(zh?"暂无已安装插件":"No plugins installed");
  const description=searching?(zh?"换个关键词，或安装新的插件。":"Try another search or install a new plugin."):tab==="installed"&&availableBuiltins.length?(zh?`有 ${availableBuiltins.length} 个内置插件可以安装。`:`${availableBuiltins.length} built-in ${availableBuiltins.length===1?"plugin is":"plugins are"} available.`):(zh?"安装插件后会显示在这里。":"Plugins will appear here after installation.");
  return <EmptyState className="flex h-40 w-full flex-col items-center justify-center gap-2 p-8"><div className="flex items-center gap-2"><Puzzle className="size-4 shrink-0 text-muted" /><p>{title}</p></div><Description>{description}</Description>{!searching&&tab==="installed"&&availableBuiltins.length>0&&<Button size="sm" variant="secondary" onPress={()=>{setQuery("");setTab("available");}}>{zh?"查看可安装插件":"Browse available plugins"}</Button>}</EmptyState>;
 };
 const visibleError=catalogError||viewError;
 return <div className="flex h-full min-h-0 flex-1 flex-col">
  {compact&&<div className="p-4"><Select aria-label={zh?"插件导航":"Plugin navigation"} value={selected||"manage"} onChange={value=>open(value==="manage"?"":String(value))}><Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger><Select.Popover><ListBox><ListBox.Item id="manage" textValue={zh?"管理插件":"Manage plugins"}>{zh?"管理插件":"Manage plugins"}<ListBox.ItemIndicator /></ListBox.Item>{installed.map(d=><ListBox.Item key={d.id} id={d.id} textValue={title(d.id)}>{title(d.id)}<ListBox.ItemIndicator /></ListBox.Item>)}</ListBox></Select.Popover></Select></div>}
  {selected&&current ? <>
   <div className="flex items-center justify-between gap-3 px-4 py-3 sm:px-6"><span className="text-sm text-muted">{title(selected)}</span>{currentPkg&&<Button size="sm" variant="ghost" onPress={()=>showSettings(currentPkg,current)}><Settings2 className="size-4" />{zh?"设置":"Settings"}</Button>}</div>
	   {current.enabled&&currentPkg?.manifest.page ? <PluginFrame key={current.digest} digest={current.digest} /> : <EmptyState className="m-auto p-6"><div className="flex items-center gap-2"><Puzzle className="size-5 shrink-0 text-muted" /><p>{current.enabled?(zh?"此插件在后台运行":"This plugin runs in the background"):(zh?"插件已暂停":"Plugin paused")}</p></div><Description>{current.enabled?(zh?"它没有独立页面，可在设置中查看设备状态。":"It has no page of its own. Check its status in settings."):(zh?"启用后，将在支持的设备上恢复运行。":"Enable to resume on supported devices.")}</Description>{!current.enabled&&<Button onPress={()=>void act(()=>plugins.deploy({...current,enabled:true}))}>{zh?"启用插件":"Enable plugin"}</Button>}<Button variant="tertiary" onPress={()=>{setDevicePlugin(current.id);}}>{zh?"查看设备":"View devices"}</Button></EmptyState>}
  </> : <div className="mx-auto flex min-h-full w-full max-w-[1440px] flex-1 flex-col gap-5 px-4 py-6 sm:px-6">
   <div className="flex flex-wrap items-center justify-between gap-3"><h1 className="text-xl font-semibold tracking-tight text-foreground">{zh?"插件":"Plugins"}</h1><Button size="sm" onPress={()=>setInstallOpen(true)}><Plus className="size-4" />{zh?"安装插件":"Install plugin"}</Button></div>
   {visibleError&&<Alert status="danger"><Alert.Indicator /><Alert.Content><Alert.Title>{visibleError}</Alert.Title></Alert.Content></Alert>}
   <div className="flex flex-wrap items-center justify-between gap-3">
    <SearchField aria-label={zh?"搜索插件":"Search plugins"} className="w-full sm:w-80" value={query} onChange={setQuery}>
     <SearchField.Group><SearchField.SearchIcon /><SearchField.Input placeholder={zh?"搜索插件":"Search plugins"} /><SearchField.ClearButton /></SearchField.Group>
    </SearchField>
    <Tabs className="shrink-0" selectedKey={tab} variant="secondary" onSelectionChange={key=>setTab(String(key))}><Tabs.ListContainer><Tabs.List className="whitespace-nowrap" aria-label={zh?"插件列表":"Plugin list"}><Tabs.Tab id="installed">{zh?"已安装":"Installed"}<Tabs.Indicator /></Tabs.Tab><Tabs.Tab id="available">{zh?"可安装":"Available"}<Tabs.Indicator /></Tabs.Tab></Tabs.List></Tabs.ListContainer></Tabs>
   </div>
		   {!catalog?<Spinner aria-label={zh?"正在加载插件":"Loading plugins"} />:<Table className="[--radius:6.4px] [--radius-2xl:16px]"><Table.ScrollContainer><Table.Content aria-label={zh?"插件":"Plugins"} className="min-w-[720px]"><Table.Header><Table.Column isRowHeader>{zh?"插件":"Plugin"}</Table.Column><Table.Column>{zh?"版本":"Version"}</Table.Column><Table.Column>{zh?"设备状态":"Device status"}</Table.Column><Table.Column>{zh?"操作":"Actions"}</Table.Column></Table.Header><Table.Body items={rows} renderEmptyState={emptyState}>
	    {row=>{const update=updatePackage(catalog,row.id);return <Table.Row id={row.id}><Table.Cell><div className="flex flex-col gap-1"><div className="flex flex-wrap items-center gap-2"><span className="text-sm font-medium">{title(row.id)}</span>{isBuiltinPlugin(catalog,row.id)&&<Chip size="sm" variant="soft" color="accent">{zh?"内置":"Built-in"}</Chip>}</div><span className="text-xs text-muted">{pluginDescription(row.pkg?.manifest,locale)}</span></div></Table.Cell><Table.Cell><span className="text-xs text-muted">{versionLabel(row.pkg)}</span></Table.Cell><Table.Cell>{summary(row.id,row.d)}</Table.Cell><Table.Cell><div className="flex items-center gap-1">
	     {row.d?<>{update&&<Button size="sm" variant="secondary" isDisabled={pending} onPress={()=>void act(()=>plugins.installPackage(update.digest),successfulUpdate)}>{zh?"更新":"Update"}</Button>}<Button size="sm" variant="secondary" onPress={()=>open(row.id)}>{zh?"打开":"Open"}</Button><Tooltip><Button isIconOnly size="sm" variant="ghost" aria-label={zh?"查看设备状态":"View device status"} onPress={()=>setDevicePlugin(row.id)}><Monitor className="size-4" /></Button><Tooltip.Content>{zh?"设备状态":"Device status"}</Tooltip.Content></Tooltip>{row.pkg&&<Tooltip><Button isIconOnly size="sm" variant="ghost" aria-label={zh?"插件设置":"Plugin settings"} onPress={()=>showSettings(row.pkg!,row.d!)}><Settings2 className="size-4" /></Button><Tooltip.Content>{zh?"设置":"Settings"}</Tooltip.Content></Tooltip>}</>:row.pkg&&<Button size="sm" isDisabled={pending} onPress={()=>void act(async()=>{await plugins.installPackage(row.pkg!.digest);setTab("installed");},successfulInstall)}>{zh?"安装":"Install"}</Button>}
	    </div></Table.Cell></Table.Row>}}
	   </Table.Body></Table.Content></Table.ScrollContainer></Table>}
  </div>}
  {settings&&<PluginSettings key={settings.deployment.id} {...settings} onClose={()=>setSettings(null)} onSaved={refresh} onUninstall={()=>{setRemoving(settings.deployment);setSettings(null);}} />}
  <Modal.Backdrop isOpen={installOpen} onOpenChange={value=>{if(!pending)setInstallOpen(value);}}><Modal.Container size="sm"><Modal.Dialog><Modal.CloseTrigger isDisabled={pending} /><Modal.Header><Modal.Icon><Puzzle className="size-5" /></Modal.Icon><Modal.Heading>{zh?"安装插件":"Install plugin"}</Modal.Heading></Modal.Header><Modal.Body><Description>{zh?"选择插件的 ZIP 文件。Portrait 会将它同步到所有设备，并在支持的设备上自动运行。离线设备将在上线后补齐。":"Choose the plugin ZIP file. Portrait syncs it to every device and runs it where supported. Offline devices catch up when they reconnect."}</Description><input ref={fileInput} type="file" accept=".zip,application/zip" hidden onChange={event=>{const file=event.target.files?.[0];event.target.value="";if(file)void act(async()=>{await plugins.install(file);setTab("installed");setInstallOpen(false);},successfulInstall);}} /></Modal.Body><Modal.Footer><Button variant="tertiary" isDisabled={pending} onPress={()=>setInstallOpen(false)}>{zh?"取消":"Cancel"}</Button><Button isPending={pending} onPress={()=>fileInput.current?.click()}><Upload className="size-4" />{zh?"选择插件文件":"Choose plugin file"}</Button></Modal.Footer></Modal.Dialog></Modal.Container></Modal.Backdrop>
  <Modal.Backdrop isOpen={devicePlugin!==null} onOpenChange={value=>{if(!value)setDevicePlugin(null);}}>
   <Modal.Container size="lg">
    <Modal.Dialog className="sm:max-w-3xl">
     <Modal.CloseTrigger />
     <Modal.Header><Modal.Heading>{devicePlugin?title(devicePlugin):""} · {zh?"设备状态":"Device status"}</Modal.Heading></Modal.Header>
     <Modal.Body>
      <Description>{zh?"所有设备都会同步插件。不支持的平台只跳过运行，仍可作为管理和访问入口。":"All devices sync the plugin. Unsupported devices skip execution and remain available as management and viewing entry points."}</Description>
      <Table className="[--radius:6.4px] [--radius-2xl:16px]">
       <Table.ScrollContainer>
        <Table.Content aria-label={zh?"设备状态":"Device status"} className="w-full">
         <Table.Header>
          <Table.Column isRowHeader>{zh?"设备":"Device"}</Table.Column>
          <Table.Column>{zh?"系统":"System"}</Table.Column>
          <Table.Column>{zh?"Portrait 版本":"Portrait version"}</Table.Column>
          <Table.Column>{zh?"插件版本":"Plugin version"}</Table.Column>
          <Table.Column className="whitespace-nowrap">{zh?"状态":"Status"}</Table.Column>
         </Table.Header>
         <Table.Body items={snapshot.nodes}>
          {node=>{
           const observation=view?.nodes.find(n=>n.node===node.id);
           const instance=observation?.instances.find(i=>i.plugin===devicePlugin);
           const status=pluginStatus(instance,locale,!!observation?.error);
           const pluginDigest=instance?.digest||instance?.desiredDigest||current?.digest;
           const pluginPackage=catalog?.packages.find(p=>p.digest===pluginDigest)||currentPkg;
           const portraitVersion=[node.version,node.build?`(${node.build})`:""].filter(Boolean).join(" ");
           const statusChip=<Chip size="sm" variant="soft" color={status.color}>{status.label}</Chip>;
           return <Table.Row id={node.id}>
            <Table.Cell>{node.name}</Table.Cell>
            <Table.Cell>{platformName(observation?.platform)}</Table.Cell>
            <Table.Cell><span className="whitespace-nowrap font-mono text-xs text-foreground/85">{portraitVersion||"—"}</span></Table.Cell>
            <Table.Cell><span className="whitespace-nowrap font-mono text-xs text-foreground/85">{pluginPackage?`${pluginPackage.manifest.version} (${pluginPackage.manifest.build})`:"—"}</span></Table.Cell>
            <Table.Cell className="whitespace-nowrap">{instance?.error?<Tooltip delay={300}>{statusChip}<Tooltip.Content>{instance.error}</Tooltip.Content></Tooltip>:statusChip}</Table.Cell>
           </Table.Row>;
          }}
         </Table.Body>
        </Table.Content>
       </Table.ScrollContainer>
      </Table>
     </Modal.Body>
     <Modal.Footer><Button variant="secondary" onPress={()=>setDevicePlugin(null)}>{zh?"关闭":"Close"}</Button></Modal.Footer>
    </Modal.Dialog>
   </Modal.Container>
  </Modal.Backdrop>
  <Modal.Backdrop isOpen={removing!==null} onOpenChange={value=>{if(!value&&!pending)setRemoving(null);}}><Modal.Container size="sm"><Modal.Dialog><Modal.CloseTrigger isDisabled={pending} /><Modal.Header><Modal.Heading>{zh?"卸载插件":"Uninstall plugin"}</Modal.Heading></Modal.Header><Modal.Body><Description>{zh?"将从整个网络卸载此插件。插件的数据会保留，重新安装后可以继续使用。":"Uninstall this plugin across the network. Its data is kept for a future reinstall."}</Description></Modal.Body><Modal.Footer><Button variant="tertiary" isDisabled={pending} onPress={()=>setRemoving(null)}>{zh?"取消":"Cancel"}</Button><Button variant="danger" isPending={pending} onPress={()=>{if(removing)void act(async()=>{await plugins.deploy({...removing,enabled:false,removed:true});setRemoving(null);open();},zh?"已卸载插件。":"Plugin uninstalled.");}}>{zh?"卸载":"Uninstall"}</Button></Modal.Footer></Modal.Dialog></Modal.Container></Modal.Backdrop>
 </div>;
}
