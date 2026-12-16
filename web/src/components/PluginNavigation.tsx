import { Button, Disclosure } from "@heroui/react";
import { Puzzle, Settings2 } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../i18n";
import { usePlugins, installedPackage, catalogPackage } from "../plugins";
import { pluginName } from "../pluginApi";

export default function PluginNavigation({ active, collapsed, expandSidebar }: { active: boolean; collapsed: boolean; expandSidebar: () => void }) {
 const {catalog,selected,open}=usePlugins();const {locale}=useI18n();const zh=locale.startsWith("zh");
 const [expanded,setExpanded]=useState(true);
 return <Disclosure className="dark" isExpanded={!collapsed&&expanded} onExpandedChange={value=>{if(collapsed){expandSidebar();setExpanded(true);}else setExpanded(value);}}>
  <Disclosure.Heading>
   <Button slot="trigger" aria-label={zh?"插件":"Plugins"} isIconOnly={collapsed} variant={active?"secondary":"ghost"} className="w-full justify-start gap-3">
    <Puzzle className="size-4 shrink-0" />
    {!collapsed&&<><span className="flex-1 text-left">{zh?"插件":"Plugins"}</span><Disclosure.Indicator /></>}
   </Button>
  </Disclosure.Heading>
  <Disclosure.Content>
   <Disclosure.Body className="flex flex-col gap-1 pt-1 pl-4">
    <Button size="sm" variant={active&&!selected?"secondary":"ghost"} className="justify-start gap-2" aria-current={active&&!selected?"page":undefined} onPress={()=>open()}><Settings2 className="size-3.5" />{zh?"管理插件":"Manage plugins"}</Button>
    {catalog?.deployments.filter(d=>!d.removed).map(d=>{
     const manifest=(installedPackage(catalog,d.id)||catalogPackage(catalog,d.id))?.manifest;
     return <Button key={d.id} size="sm" variant={active&&selected===d.id?"secondary":"ghost"} className="justify-start gap-2" aria-current={active&&selected===d.id?"page":undefined} onPress={()=>open(d.id)}><Puzzle className="size-3.5" /><span className="truncate">{pluginName(manifest,locale,d.id)}</span></Button>;
    })}
   </Disclosure.Body>
  </Disclosure.Content>
 </Disclosure>;
}
