import { Alert, Button, Description, FieldError, Form, Input, Label, ListBox, Modal, NumberField, Select, Switch, TextField } from "@heroui/react";
import { Settings2 } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../i18n";
import { errorMessage } from "../api";
import { plugins, pluginName, type Deployment, type PluginPackage } from "../pluginApi";

export default function PluginSettings({ pkg, deployment, onClose, onSaved, onUninstall }: { pkg: PluginPackage; deployment: Deployment; onClose: () => void; onSaved: () => Promise<void>; onUninstall: () => void }) {
 const {locale}=useI18n();const zh=locale.startsWith("zh");const schema=pkg.manifest.configSchema;
 const [enabled,setEnabled]=useState(deployment.enabled);
 const [values,setValues]=useState<Record<string,unknown>>(()=>({...Object.fromEntries(Object.entries(schema?.properties||{}).filter(([,p])=>p.default!==undefined).map(([key,p])=>[key,p.default])),...deployment.config}));
 const [pending,setPending]=useState(false);const [error,setError]=useState("");
 const update=(key:string,value:unknown)=>setValues(current=>({...current,[key]:value}));
 const save=async()=>{setError("");setPending(true);try{await plugins.deploy({...deployment,enabled,config:values});await onSaved();onClose();}catch(e){setError(errorMessage(e));}finally{setPending(false);}};
 return <Modal.Backdrop isOpen onOpenChange={open=>{if(!open&&!pending)onClose();}}>
  <Modal.Container size="sm"><Modal.Dialog>
   <Modal.CloseTrigger isDisabled={pending} />
   <Modal.Header><Modal.Icon><Settings2 className="size-5" /></Modal.Icon><Modal.Heading>{pluginName(pkg.manifest,locale,deployment.id)}</Modal.Heading></Modal.Header>
   <Modal.Body>
    <Form id="plugin-settings" className="flex flex-col gap-5" onSubmit={event=>{event.preventDefault();void save();}}>
     <Switch className="w-full rounded-[12px] bg-surface-secondary px-4 py-3" isSelected={enabled} size="sm" onChange={setEnabled}><Switch.Content className="flex w-full flex-col items-stretch gap-2"><div className="flex w-full items-center justify-between gap-4"><Label>{zh?"启用插件":"Enable plugin"}</Label><Switch.Control className="shrink-0"><Switch.Thumb /></Switch.Control></div><Description>{zh?"在所有支持的设备上运行。":"Run on all supported devices."}</Description></Switch.Content></Switch>
     {Object.entries(schema?.properties||{}).map(([key,field])=>{
      const title=field.titles?.[locale]||field.titles?.[locale.split("-")[0]]||field.title||key.replace(/([a-z])([A-Z])/g,"$1 $2");
      const description=field.descriptions?.[locale]||field.descriptions?.[locale.split("-")[0]]||field.description;
      const required=schema?.required?.includes(key);
      if(field.enum)return <Select key={key} isRequired={required} value={String(field.enum.findIndex(v=>v===values[key]))} onChange={index=>update(key,field.enum![Number(index)])}><Label>{title}</Label><Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger><Select.Popover><ListBox>{field.enum.map((value,index)=><ListBox.Item key={index} id={String(index)} textValue={String(value)}>{String(value)}<ListBox.ItemIndicator /></ListBox.Item>)}</ListBox></Select.Popover>{description&&<Description>{description}</Description>}<FieldError /></Select>;
      if(field.type==="boolean")return <Switch key={key} isSelected={Boolean(values[key])} onChange={value=>update(key,value)}><Switch.Control><Switch.Thumb /></Switch.Control><Switch.Content><Label>{title}</Label>{description&&<Description>{description}</Description>}</Switch.Content></Switch>;
      if(field.type==="number"||field.type==="integer")return <NumberField key={key} name={key} isRequired={required} value={typeof values[key]==="number"?values[key] as number:NaN} minValue={field.minimum} maxValue={field.maximum} step={field.type==="integer"?1:undefined} onChange={value=>update(key,value)}><Label>{title}</Label><NumberField.Group><NumberField.DecrementButton /><NumberField.Input /><NumberField.IncrementButton /></NumberField.Group>{description&&<Description>{description}</Description>}<FieldError /></NumberField>;
      return <TextField key={key} name={key} isRequired={required} value={String(values[key]??"")} onChange={value=>update(key,value)}><Label>{title}</Label><Input />{description&&<Description>{description}</Description>}<FieldError /></TextField>;
     })}
     {!Object.keys(schema?.properties||{}).length&&<Description>{zh?"此插件无需额外设置。":"No additional settings are needed."}</Description>}
     <Description>{zh?"设置会自动同步到所有设备。":"Settings sync automatically to every device."}</Description>
     {error&&<Alert status="danger"><Alert.Indicator /><Alert.Content><Alert.Title>{error}</Alert.Title></Alert.Content></Alert>}
    </Form>
   </Modal.Body>
   <Modal.Footer><Button variant="ghost" isDisabled={pending} onPress={onUninstall}>{zh?"卸载插件":"Uninstall"}</Button><Button variant="tertiary" isDisabled={pending} onPress={onClose}>{zh?"取消":"Cancel"}</Button><Button type="submit" form="plugin-settings" isPending={pending}>{zh?"保存":"Save"}</Button></Modal.Footer>
  </Modal.Dialog></Modal.Container>
 </Modal.Backdrop>;
}
