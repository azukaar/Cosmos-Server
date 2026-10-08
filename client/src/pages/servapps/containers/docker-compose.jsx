// material-ui
import * as React from 'react';
import { Alert, Button, Checkbox, FormControlLabel, FormLabel, Stack, Typography } from '@mui/material';
import { WarningOutlined, PlusCircleOutlined, CopyOutlined, ExclamationCircleOutlined, SyncOutlined, UserOutlined, KeyOutlined, ArrowUpOutlined, FileZipOutlined, ArrowDownOutlined, ConsoleSqlOutlined } from '@ant-design/icons';
import Table from '@mui/material/Table';
import TableBody from '@mui/material/TableBody';
import TableCell from '@mui/material/TableCell';
import TableContainer from '@mui/material/TableContainer';
import TableHead from '@mui/material/TableHead';
import TableRow from '@mui/material/TableRow';
import Paper from '@mui/material/Paper';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import TextField from '@mui/material/TextField';
import CircularProgress from '@mui/material/CircularProgress';
import Chip from '@mui/material/Chip';
import IconButton from '@mui/material/IconButton';
import * as API from '../../../api';
import MainCard from '../../../components/MainCard';
import { useEffect, useState } from 'react';
import ResponsiveButton from '../../../components/responseiveButton';
import UploadButtons from '../../../components/fileUpload';
import NewDockerService from './newService';
import yaml from 'js-yaml';
import { looksLikeJsonOrHjson, parseJsonOrHjson, toHjson, toJson } from '../../../utils/hjson';
import { HjsonCopyButton, HjsonExportButton, HjsonFormatHint, HjsonFormatToggle, HjsonFormatTooltip, useJsonDisplayPreference } from '../../../components/hjsonFormatControls';
import { CosmosCollapse, CosmosFormDivider, CosmosInputPassword, CosmosInputText, CosmosSelect } from '../../config/users/formShortcuts';
import VolumeContainerSetup from './volumes';
import DockerContainerSetup from './setup';
import whiskers from 'whiskers';
import {version} from '../../../../../package.json';
import cmp from 'semver-compare';
import { HostnameChecker, getHostnameFromName } from '../../../utils/routes';
import { CosmosContainerPicker } from '../../config/users/containerPicker';
import { randomString } from '../../../utils/indexs';
import { useTranslation } from 'react-i18next';
import { FilePickerButton } from '../../../components/filePicker';
import PermissionGuard from '../../../components/permissionGuard';
import { PERM_RESOURCES } from '../../../utils/permissions';


function checkIsOnline() {
  API.isOnline().then((res) => {
    window.location.reload();
  }).catch((err) => {
    setTimeout(() => {
      checkIsOnline();
    }, 1000);
  });
}

const preStyle = {
  backgroundColor: '#000',
  color: '#fff',
  padding: '10px',
  borderRadius: '5px',
  overflow: 'auto',
  maxHeight: '520px',
  maxWidth: '100%',
  width: '100%',
  margin: '0',
  position: 'relative',
  fontSize: '12px',
  fontFamily: 'monospace',
  whiteSpace: 'pre-wrap',
  wordWrap: 'break-word',
  wordBreak: 'break-all',
  lineHeight: '1.5',
  boxShadow: '0 0 10px rgba(0,0,0,0.5)',
  border: '1px solid rgba(255,255,255,0.1)',
  boxSizing: 'border-box',
  marginBottom: '10px',
  marginTop: '10px',
  marginLeft: '0',
  marginRight: '0',
}

const isNewerVersion = (minver) => {
  return cmp(version, minver) === -1;
}

const cleanUpStore = (service) => {
  let newService = Object.assign({}, service);
  delete newService['cosmos-installer'];
  delete newService['x-cosmos-installer'];
  return newService;
}

const convertDockerCompose = (config, serviceName, dockerCompose, setYmlError) => {
      let doc;

      try {
        doc = yaml.load(dockerCompose);

        if (typeof doc === 'object' && doc !== null && Object.keys(doc).length > 0 &&
          !doc.services && !doc.networks && !doc.volumes) {
          doc = {
            services: Object.assign({}, doc)
          }
        }

        // convert to the proper format
        if (doc.services) {
          Object.keys(doc.services).forEach((key) => {
            // convert volumes
            if (doc.services[key].volumes) {
              if (Array.isArray(doc.services[key].volumes)) {
                let volumes = [];
                doc.services[key].volumes.forEach((volume) => {
                  if (typeof volume === 'object') {
                    volumes.push(volume);
                  } else {
                    let volumeSplit = volume.split(':');
                    // Compose short syntax: SOURCE:TARGET[:MODE...] where MODE
                    // may include subpath (volume subpath) and ro (read-only).
                    let volumeObj = {
                      source: volumeSplit[0],
                      target: volumeSplit[1] || "",
                      type: (volume[0] === '/' || volume[0] === '.') ? 'bind' : 'volume',
                    };
                    const modeSegments = (volumeSplit[2] || '').split(',').map((m) => m.trim()).filter(Boolean);
                    const subpath = modeSegments.find((m) => m.indexOf('/') > -1 || (m !== 'ro' && m !== 'rw' && m !== 'z' && m !== 'Z' && m !== 'cached' && m !== 'delegated' && m !== 'consistent'));
                    if (subpath) {
                      volumeObj.subpath = subpath;
                    }
                    if (modeSegments.includes('ro')) {
                      volumeObj.readOnly = true;
                    }
                    volumes.push(volumeObj);
                  }
                });
                doc.services[key].volumes = volumes;
              }
            }

            if(doc.services[key].volumes)
              Object.values(doc.services[key].volumes).forEach((volume) => {
                if (volume.source && volume.source[0] === '.') {
                  let defaultPath = (config && config.DockerConfig && config.DockerConfig.DefaultDataPath) || "/cosmos-storage"
                  volume.source = defaultPath + volume.source.replace('.', '');
                }
              });

            // convert expose
            if (doc.services[key].expose) {
              doc.services[key].expose = doc.services[key].expose.map((port) => {
                return '' + port;
              })
            }

            // convert ports
            if (doc.services[key].ports && Array.isArray(doc.services[key].ports)) {
              let ports = [];
              doc.services[key].ports.forEach((port) => {
                if (typeof port === 'string') {
                  ports.push(port);
                  return;
                }
                ports.push(`${port.published}:${port.target}/${port.protocol || 'tcp'}`);
              });
              doc.services[key].ports = ports;
            }

            //convert user
            if (doc.services[key].user) {
              doc.services[key].user = '' + doc.services[key].user;
            }

            // convert labels: 
            if (doc.services[key].labels) {
              if (Array.isArray(doc.services[key].labels)) {
                let labels = {};
                doc.services[key].labels.forEach((label) => {
                  const [key, value] = label.split(/=(.*)/s);
                  labels['' + key] = '' + value;
                });
                doc.services[key].labels = labels;
              }
              if (typeof doc.services[key].labels == 'object') {
                let labels = {};
                Object.keys(doc.services[key].labels).forEach((keylabel) => {
                  labels['' + keylabel] = '' + doc.services[key].labels[keylabel];
                });
                doc.services[key].labels = labels;
              }
            }

            // convert environment
            if (doc.services[key].environment) {
              if (!Array.isArray(doc.services[key].environment)) {
                let environment = [];
                Object.keys(doc.services[key].environment).forEach((keyenv) => {
                  environment.push(keyenv + '=' + doc.services[key].environment[keyenv]);
                });
                doc.services[key].environment = environment;
              }
            }

            // convert Sysctls array to map
            if (doc.services[key].sysctls) {
              if (Array.isArray(doc.services[key].sysctls)) {
                let sysctls = {};
                doc.services[key].sysctls.forEach((sysctl) => {
                  sysctls['' + sysctl] = '';
                });
                doc.services[key].sysctls = sysctls;
              }
            }

            // convert network
            if (doc.services[key].networks) {
              if (Array.isArray(doc.services[key].networks)) {
                let networks = {};
                doc.services[key].networks.forEach((network) => {
                  if (typeof network === 'object') {
                    networks['' + network.name] = network;
                  }
                  else
                    networks['' + network] = {};
                });
                doc.services[key].networks = networks;
              }
            }

            // convert devices
            if (doc.services[key].devices) {
              if (Array.isArray(doc.services[key].devices)) {
                let devices = [];
                doc.services[key].devices.forEach((device) => {
                  if(device.indexOf(':') === -1) {
                    devices.push(device + ':' + device);
                  } else {
                    devices.push(device);
                  }
                });
                doc.services[key].devices = devices;
              }
            }

            // convert command: pass through docker-compose's native form. A string is
            // shell-form (server tokenizes into args), an array is exec-form
            // (server uses it verbatim). Previously arrays were force-joined into
            // a single string, which both broke exec-form commands and mangled
            // shell quoting. Normalize stray non-string/non-array scalar values to
            // a string, but leave genuine arrays intact.
            if (doc.services[key].command && typeof doc.services[key].command !== 'string' && !Array.isArray(doc.services[key].command)) {
                doc.services[key].command = String(doc.services[key].command);
            }

            // convert shm_size: docker-compose uses a byte-size string
            // (e.g. "64mb", "1gb") — keep it as a string so the backend can
            // parse it with the same semantics as docker-compose itself.
            if (doc.services[key].shm_size) {
              if (typeof doc.services[key].shm_size !== 'string') {
                // Accept a bare number for backward compat with older compose
                // files, but normalize it to a byte-size string (raw bytes).
                doc.services[key].shm_size = String(doc.services[key].shm_size) + 'b';
              }
            }

            // convert DependsOn
            if (doc.services[key].depends_on) {
              if (Array.isArray(doc.services[key].depends_on)) {
                let depends_on = {};
                doc.services[key].depends_on.forEach((depend, index) => {
                  if (typeof depend === 'object') {
                    depends_on[index] = depend;
                  } else {
                    depends_on['' + depend] = {}; 
                  }
                });
                doc.services[key].depends_on = depends_on;
              }
            }

            // convert healthcheck: docker-compose uses duration strings
            // (e.g. "15s", "1m30s", "5m") for interval/timeout/start_period —
            // keep them as strings so the backend can parse them with the same
            // semantics as docker-compose itself.
            if (doc.services[key].healthcheck) {
              const durationFields = ["timeout", "interval", "start_period"];
              durationFields.forEach((valT) => {
                const val = doc.services[key].healthcheck[valT];
                if (typeof val === 'number' && !Number.isNaN(val)) {
                  // Accept a bare number for backward compat with older compose
                  // files, but normalize it to a duration string (seconds).
                  doc.services[key].healthcheck[valT] = String(val) + 's';
                }
              });
            }

            // ensure hostname
            if (!doc.services[key].hostname) {
              doc.services[key].hostname = key;
            }
            
            // if service name is set, namespace the keys
            if (serviceName) {
              let newKey = serviceName + '-' + key;
              doc.services[newKey] = doc.services[key];
              doc.services[newKey].old_key = key;
              delete doc.services[key];
              key = newKey;
            }

            // ensure container_name
            if (!doc.services[key].container_name) {
              doc.services[key].container_name = key;
            }
          });

          // ensure depends on names
          Object.keys(doc.services).forEach((key) => {
            if (doc.services[key].depends_on) {
              Object.keys(doc.services[key].depends_on).forEach((depend) => {
                Object.keys(doc.services).forEach((potentialMatch) => {
                  if (doc.services[potentialMatch].old_key === depend) {
                    let name = doc.services[potentialMatch].container_name || potentialMatch;
                    doc.services[key].depends_on[name] = doc.services[key].depends_on[depend];
                    if (name !== depend) {
                      delete doc.services[key].depends_on[depend];
                    }
                  }
                });
              });
            }
          });

          // ensure network mode names
          Object.keys(doc.services).forEach((key) => {
            if (doc.services[key].network_mode) {
              if (doc.services[key].network_mode && (doc.services[key].network_mode.startsWith('service:') || doc.services[key].network_mode.startsWith('container:'))) {
                let service = doc.services[key].network_mode.split(':')[1];
                let found = false;
                Object.keys(doc.services).forEach((potentialMatch) => {
                  if (doc.services[potentialMatch].old_key === service) {
                    found = true;
                    doc.services[key].network_mode = 'container:' + (doc.services[potentialMatch].container_name || potentialMatch);
                  }
                });
                if (!found) {
                  doc.services[key].network_mode = 'container:NOT_FOUND';
                }
              }
            }
          });

          // for each network mode that are container, add a label and remove hostname
          Object.keys(doc.services).forEach((key) => {
            if (doc.services[key].network_mode && (doc.services[key].network_mode.startsWith('service:') || doc.services[key].network_mode.startsWith('container:'))) {
              doc.services[key].labels = doc.services[key].labels || {};
              doc.services[key].labels['cosmos-force-network-mode'] = doc.services[key].network_mode;
              
              // remove hostname
              if (doc.services[key].hostname) {
                delete doc.services[key].hostname;
              }
            }
          });
          
          // clean up old-keys
          Object.keys(doc.services).forEach((key) => {
            delete doc.services[key].old_key;
          });
        }

        // convert networks
        if (doc.networks) {
          if (Array.isArray(doc.networks)) {
            let networks = {};
            doc.networks.forEach((network) => {
              if (typeof network === 'object') {
                networks['' + network.name] = network;
              }
              else
                networks['' + network] = {};
            });
            doc.networks = networks;
          } else {
            let networks = {};
            Object.keys(doc.networks).forEach((key) => {
              networks['' + key] = doc.networks[key] || {};
            });
            doc.networks = networks;
          }
        }

        // convert volumes
        if (doc.volumes) {
          if (Array.isArray(doc.volumes)) {
            let volumes = {};
            doc.volumes.forEach((volume) => {
              if (!volume) {
                volume = {};
              }
              if (typeof volume === 'object') {
                volumes['' + volume.name] = volume;
              }
              else
                volumes['' + volume] = {};
            });
            doc.volumes = volumes;
          } else {
            let volumes = {};
            Object.keys(doc.volumes).forEach((key) => {
              volumes['' + key] = doc.volumes[key] || {};
            });
            doc.volumes = volumes;
          }
        }

        // create default network
        let hasDefaultNetwork = false;
        if (doc.services) {
          Object.keys(doc.services).forEach((key) => {
            if(!doc.services[key].network_mode) {
              doc.services[key].network_mode = 'cosmos-' + serviceName + '-default';
              hasDefaultNetwork = true;
            }
          });
        }

        if(hasDefaultNetwork) {
          if(!doc.networks) {
            doc.networks = {}
          }
          
          doc.networks['cosmos-' + serviceName + '-default'] = {}
        }

        // stack up
        if (doc.services && Object.keys(doc.services).length > 1) {
          let hasMain = false;
          Object.keys(doc.services).forEach((key) => {
            if(!doc.services[key].labels) {
              doc.services[key].labels = {};
            }
            if(!doc.services[key].labels['cosmos.stack'])
              doc.services[key].labels['cosmos.stack'] = serviceName;
            if(doc.services[key].labels['cosmos.stack.main'])
              hasMain = true;
          });

          if(!hasMain) {
            Object.keys(doc.services).forEach((key) => {
              if(!hasMain) {
                if(doc.services[key].labels['cosmos.stack'] == serviceName) {
                  doc.services[key].labels['cosmos.stack.main'] = "true";
                  hasMain = true;
                }
              }
            });
          }
        }

        // cosmos features
        if (doc.services) {
          Object.keys(doc.services).forEach((key) => {
            if(doc.services[key]['x-routes']) {
              doc.services[key].routes = doc.services[key]['x-routes'];
              delete doc.services[key]['x-routes'];
            }
          });
          
          if(doc.services['x-post-install']) {
            doc['cosmos-installer'] = doc.services['x-post-install'];
            delete doc.services['x-post-install'];
          }
        }
        
        // enable market features
        if (doc['x-cosmos-installer']) {
          doc['cosmos-installer'] = doc['x-cosmos-installer'];
          delete doc['x-cosmos-installer'];
        }

        return doc;
      } catch (e) {
        setYmlError(e.message);
        return;
      }
}

const DockerComposeImport = ({ refresh, dockerComposeInit, installerInit, defaultName }) => {
  const { t, i18n } = useTranslation();
  const cleanDefaultName = defaultName && defaultName.replace(/\s/g, '-').replace(/[^a-zA-Z0-9-]/g, '');
  const [step, setStep] = useState(0);
  const [isLoading, setIsLoading] = useState(false);
  const [openModal, setOpenModal] = useState(false);
  const [dockerCompose, setDockerCompose] = useState('');
  // Display-only reformat of the source text: parsing always uses the source.
  const [composeDisplay, setComposeDisplay] = useState(null);
  const [jsonDisplay, setJsonDisplay] = useJsonDisplayPreference();

  // Only JSON-ish documents can be re-rendered — drives the toggle visibility.
  const isJsonDoc = React.useMemo(
    () => dockerCompose !== '' && looksLikeJsonOrHjson(dockerCompose),
    [dockerCompose]
  );

  // Re-render the pasted document as Hjson or strict JSON; one that does not
  // parse is left alone (its error surfaces in ymlError).
  const switchComposeDisplay = (json) => {
    setJsonDisplay(json);
    try {
      const parsed = parseJsonOrHjson(dockerCompose);
      setComposeDisplay(json ? toJson(parsed) : toHjson(parsed));
    } catch (e) {
      setComposeDisplay(null);
    }
  };

  // The download is strict JSON whatever the view shows.
  const getImportExportJson = () => toJson(parseJsonOrHjson(dockerCompose));
  const [service, setService] = useState({});
  const [ymlError, setYmlError] = useState('');
  const [serviceName, setServiceName] = useState(null);
  const [hostnames, setHostnames] = useState({});
  const [overrides, setOverrides] = useState({});
  const [context, setContext] = useState({});
  const [installer, setInstaller] = useState(installerInit);
  const [config, setConfig] = useState({});
  const [rootProtocol, setRootProtocol] = useState('https');
  const [envContent, setEnvContent] = useState('');
  const [detectedEnvVars, setDetectedEnvVars] = useState([]);

  // Extract ${VAR} patterns from docker compose
  const extractEnvVars = (compose) => {
    const regex = /\$\{([^}:]+)(?::-[^}]*)?\}/g;
    const vars = new Set();
    let match;
    while ((match = regex.exec(compose)) !== null) {
      vars.add(match[1]);
    }
    return Array.from(vars).sort();
  };

  // Parse .env content into key-value object
  const parseEnvContent = (content) => {
    const envMap = {};
    content.split('\n').forEach(line => {
      const trimmed = line.trim();
      if (trimmed && !trimmed.startsWith('#')) {
        const eqIndex = trimmed.indexOf('=');
        if (eqIndex > 0) {
          const key = trimmed.substring(0, eqIndex).trim();
          const value = trimmed.substring(eqIndex + 1).trim();
          envMap[key] = value;
        }
      }
    });
    return envMap;
  };

  // Apply env substitution to compose
  const applyEnvSubstitution = (compose, envMap) => {
    return compose.replace(/\$\{([^}:]+)(:-([^}]*))?\}/g, (match, varName, defaultPart, defaultValue) => {
      if (envMap[varName] !== undefined && envMap[varName] !== '') {
        return envMap[varName];
      }
      if (defaultValue !== undefined) {
        return defaultValue;
      }
      return match;
    });
  };

  // Update detected env vars when compose changes
  useEffect(() => {
    if (dockerCompose) {
      const vars = extractEnvVars(dockerCompose);
      if (JSON.stringify(vars) !== JSON.stringify(detectedEnvVars)) {
        setDetectedEnvVars(vars);
        // Generate placeholder .env content for new vars
        const currentEnv = parseEnvContent(envContent);
        const newEnvLines = vars.map(v => {
          if (currentEnv[v] !== undefined) {
            return `${v}=${currentEnv[v]}`;
          }
          return `${v}=`;
        });
        setEnvContent(newEnvLines.join('\n'));
      }
    } else {
      setDetectedEnvVars([]);
      setEnvContent('');
    }
  }, [dockerCompose]);

  let hostnameErrors = () => {
    let broken = false;
    Object.values(hostnames).forEach((service) => {
      Object.values(service).forEach((route) => {
        if(!route.host || route.host.match(/\s/g)) {
          broken = true;
        }
      });
    });
    return broken;
  }

  const [passwords, setPasswords] = useState([
    randomString(24),
    randomString(24),
    randomString(24),
    randomString(24)
  ]);

  const resetPassword = () => {
    setPasswords([
      randomString(24),
      randomString(24),
      randomString(24),
      randomString(24)
    ]);
  }


  function refreshConfig() {
    API.config.get().then((res) => {
      setRootProtocol(res.isHTTPS === false ? 'http' : 'https');
      setConfig(res.data);
    });
  }

  React.useEffect(() => {
    refreshConfig();
  }, []);

  useEffect(() => {
    if (!openModal) {
      return;
    }
    if(dockerComposeInit)
      fetch(dockerComposeInit)
        .then((res) => res.text())
        .then((text) => {
          setDockerCompose(text);
      });
  }, [openModal, dockerComposeInit]);

  useEffect(() => {
    setOverrides({});
  }, [serviceName, hostnames, context]);

  useEffect(() => {
    if (!openModal || dockerCompose === '') {
      return;
    }

      setYmlError('');
      if (dockerCompose === '') {
        return;
      }
    
    try {
      // Apply env substitution
      const envMap = parseEnvContent(envContent);
      const envSubstitutedCompose = applyEnvSubstitution(dockerCompose, envMap);

      console.log('envSubstitutedCompose', envSubstitutedCompose);

      let isJson = envSubstitutedCompose && envSubstitutedCompose.trim().startsWith('{') && envSubstitutedCompose.trim().endsWith('}');

      const rendered = whiskers.render(envSubstitutedCompose.replace(/{StaticServiceName}/ig, serviceName), {
        ServiceName: serviceName,
        Hostnames: hostnames,
        Context: context,
        Passwords: passwords,
        CPU_ARCH: API.CPU_ARCH,
        CPU_AVX: API.CPU_AVX,
        DefaultDataPath: (config && config.DockerConfig && config.DockerConfig.DefaultDataPath) || "/cosmos-storage",
        RootHostname: (config && config.HTTPConfig && config.HTTPConfig.Hostname) || window.location.hostname,
        RootProtocol: rootProtocol,
      });

      console.log('rendered', rendered);

      let jsoned;
      if(isJson) {
        jsoned = parseJsonOrHjson(rendered);
      } else {
        jsoned = convertDockerCompose(config, serviceName, rendered, setYmlError);
        console.log('jsoned', jsoned);
      }
      
      if(!serviceName && !Object.keys(service).length) {
        if(jsoned['name'] && jsoned['name'].trim() !== '') {
          setServiceName(jsoned['name']);
        } else if (jsoned['services'] && Object.keys(jsoned['services']).length > 0 && Object.keys(jsoned['services'])[0].trim() !== '') {
          setServiceName(Object.keys(jsoned['services'])[0]);
        } else {
          setServiceName(cleanDefaultName || 'default-service');
        }
      }

      if (typeof jsoned['cosmos-installer'] === 'object' || typeof jsoned['x-cosmos-installer'] === 'object') {
        setInstaller(true);

        if (jsoned.services) {
          // GENERATE HOSTNAMES FORM
          let newHostnames = {};
          Object.keys(jsoned.services).forEach((key) => {
            if (jsoned.services[key].routes) {
              let routeId = 0;
              jsoned.services[key].routes.forEach((route) => {
                if (route.useHost) {
                  let newRoute = Object.assign({}, route);
                  if (route.useHost === true) {
                    newRoute.host = getHostnameFromName(key + (routeId > 0 ? '-' + routeId : ''), newRoute, config);
                  }
                  
                  if(!newHostnames[key]) newHostnames[key] = {};


                  if(!newHostnames[key][route.name]) {
                    newHostnames[key][route.name] = newRoute;
                    if(hostnames[key] && hostnames[key][route.name]) {
                      newHostnames[key][route.name].host = hostnames[key][route.name].host;
                    }
                  }
                }
              });
            }
          });

          if(JSON.stringify(newHostnames) !== JSON.stringify(hostnames))
            setHostnames({...newHostnames});

          let newVolumes = [];

          // SET DEFAULT CONTEXT
          let newContext = {};
          if (jsoned['cosmos-installer'] && jsoned['cosmos-installer'].form) {
            jsoned['cosmos-installer'].form.forEach((field) => {
              [field.name, field['name-container']].forEach((fieldName) => {
                if(typeof context[fieldName] === "undefined" && typeof field.initialValue !== "undefined") {
                  newContext[fieldName] = field.initialValue;
                } else if (typeof context[fieldName] !== "undefined") {
                  newContext[fieldName] = context[fieldName];
                }
              });
            });
          }
          
          if(JSON.stringify(Object.keys(newContext)) !== JSON.stringify(Object.keys(context)))
            setContext({...newContext});

          Object.keys(jsoned.services).forEach((key) => {
            // APPLY OVERRIDE
            if (overrides[key]) {
              // prevent customizing static volumes
              if (jsoned.services[key].volumes && jsoned['cosmos-installer'] && jsoned['cosmos-installer']['frozen-volumes']) {
                jsoned['cosmos-installer']['frozen-volumes'].forEach((volumeName) => {
                  const keyVolume = overrides[key].volumes.findIndex((v) => {
                    return v.source === volumeName;
                  });
                  delete overrides[key].volumes[keyVolume];
                });
              }

              jsoned.services[key] = {
                ...jsoned.services[key],
                ...overrides[key],
              };
            }

            // APPLY HOSTNAMES
            if (hostnames[key]) {
              if (jsoned.services[key].routes) {
                jsoned.services[key].routes.forEach((route) => {
                  if (hostnames[key][route.name]) {
                    route.host = hostnames[key][route.name].host;
                  }
                });
              }
            }

            // CREATE NEW VOLUMES
            if (jsoned.services[key].volumes) {
              jsoned.services[key].volumes.forEach((volume) => {
                if (typeof volume === 'object' && !volume.source.startsWith('/') && !volume.existing) {
                  newVolumes.push(volume);
                } else if (typeof volume === 'object' && volume.existing) {
                  delete volume.existing;
                }
              });
            }
          });

          if (newVolumes.length > 0) {
            jsoned.volumes = jsoned.volumes || {};
            newVolumes.forEach((volume) => {
              jsoned.volumes[volume.source] = {
              };
            });
          }

          // CREATE DEFAULT NETWORK
          if(!jsoned['cosmos-installer'] || !jsoned['cosmos-installer']['skip-default-network']) {
            let hasDefaultNetwork = false;
            if (jsoned.services) {
              Object.keys(jsoned.services).forEach((key) => {
                if(!jsoned.services[key].network_mode) {
                  jsoned.services[key].network_mode = 'cosmos-' + serviceName + '-default';
                  hasDefaultNetwork = true;
                }
              });
            }

            if(hasDefaultNetwork) {
              if(!jsoned.networks) {
                jsoned.networks = {}
              }
              
              jsoned.networks['cosmos-' + serviceName + '-default'] = {
                Labels: {
                  'cosmos.stack': serviceName,
                }
              }
            }
          }
        }

        setService(jsoned);
      } else {
        setService(jsoned);
      }
    } catch (e) {
      setYmlError(e.message);
      return;
    }
  }, [openModal, dockerCompose, serviceName, hostnames, overrides, installer, config, rootProtocol, envContent]);

  const openModalFunc = () => {
    setOpenModal(true);
    setStep(0);
    setService({});
    setYmlError(null);
    setOverrides({});
    setHostnames({});
    setContext({});
    setDockerCompose('');
                setComposeDisplay(null);
    setInstaller(installerInit);
    setServiceName(null);
    resetPassword();
  }

  return <>
    <Dialog open={openModal} onClose={() => setOpenModal(false)} fullWidth maxWidth={'sm'}>
      <DialogTitle>{installer ? t('mgmt.servapps.compose.installTitle') : t('mgmt.servapps.importComposeFileButton')}</DialogTitle>
      <DialogContent style={{ width: '100%' }}>
        <DialogContentText>
          {step === 0 && !installer && <><Stack spacing={2}>


            <Stack direction="row" spacing={2}>
              <UploadButtons
                accept='.yml,.yaml,.json'
                label={t('mgmt.servapps.compose.uploadCompose')}
                OnChange={(e) => {
                  const file = e.target.files[0];
                  const reader = new FileReader();
                  reader.onload = (e) => {
                    setDockerCompose(e.target.result);
                setComposeDisplay(null);
                  };
                  reader.readAsText(file);
                }}
              />

              {detectedEnvVars.length > 0 && <UploadButtons
                label={t('mgmt.servapps.compose.uploadEnv')}
                OnChange={(e) => {
                  const file = e.target.files[0];
                  const reader = new FileReader();
                  reader.onload = (e) => {
                    setEnvContent(e.target.result);
                  };
                  reader.readAsText(file);
                }}
              />}
            </Stack>

            <div style={{ color: 'red' }}>
              {ymlError}
            </div>

            {detectedEnvVars.length > 0 && (<>
              <div>{t('mgmt.servapps.compose.envVarsDetected')}</div>
              <TextField
                multiline
                placeholder="VAR=value"
                fullWidth
                value={envContent}
                onChange={(e) => setEnvContent(e.target.value)}
                sx={{...preStyle, maxHeight: '200px'}}
                InputProps={{
                  sx: {
                    color: '#EEE',
                  }
                }}
                minRows={Math.min(detectedEnvVars.length, 5)}></TextField>
            </>)}

            <Stack direction="row" spacing={0.5} alignItems="center" sx={{ flexWrap: 'wrap' }}>
              <span style={{ marginRight: 'auto' }}>{t('mgmt.servapps.compose.composeSourceLabel')}</span>
              {isJsonDoc && <>
                <HjsonFormatToggle value={jsonDisplay} onChange={switchComposeDisplay}
                  tooltip={<HjsonFormatTooltip extra={t('mgmt.servapps.compose.composeFormatsHelp')} />} />
                <HjsonCopyButton getText={() => composeDisplay === null ? dockerCompose : composeDisplay} />
                <HjsonExportButton getText={getImportExportJson} />
              </>}
            </Stack>
            {isJsonDoc && <HjsonFormatHint json={jsonDisplay} sx={{ mt: 0.5 }} />}

            <TextField
              multiline
              placeholder={t('mgmt.servapps.pasteComposeButton.pasteComposePlaceholder')}
              fullWidth
              value={composeDisplay === null ? dockerCompose : composeDisplay}
              onChange={(e) => {
                setDockerCompose(e.target.value);
                setComposeDisplay(null);
              }}
              sx={{...preStyle, maxHeight: detectedEnvVars.length > 0 ? '400px' : '520px'}}
              InputProps={{
                sx: {
                  color: '#EEE',
                }
              }}
              minRows={detectedEnvVars.length > 0 ? 15 : 20}></TextField>
          </Stack></>}

          {step === 0 && installer && <><Stack spacing={2}>
            <div style={{ color: 'red' }}>
              {ymlError}
            </div>

            {!ymlError && (<><FormLabel>{t('mgmt.servApps.newContainer.serviceNameInput')}</FormLabel>

              <TextField label="" value={serviceName} onChange={(e) => setServiceName(e.target.value)} />

              {service['cosmos-installer'] && service['cosmos-installer'].form && service['cosmos-installer'].form.map((formElement) => {
                return formElement.type === 'checkbox' ?
                <FormControlLabel
                  control={<Checkbox checked={context[formElement.name]} onChange={(e) => {
                    setContext({ ...context, [formElement.name]: e.target.checked });
                  }
                  } />}
                  label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                /> : (formElement.type === 'password' || formElement.type === 'email') ?
                  <TextField
                  label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                  value={context[formElement.name]}
                  type={formElement.type}
                  onChange={(e) => {
                    setContext({ ...context, [formElement.name]: e.target.value });
                  }
                  } />
                :  (formElement.type === 'select') ?
                    <CosmosSelect
                    name={formElement.name} 
                    label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                    formik={{
                      values: {
                        [formElement.name] : context[formElement.name]
                      },
                      touched: {},
                      errors: {},
                      setFieldValue: () => {},
                      handleChange: () => {}
                    }}
                    onChange={(e) => {
                      setContext({ ...context, [formElement.name]: e.target.value });
                    }}
                    options={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.options'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.options'] || formElement.options }
                  />
                : formElement.type === 'hostname' ? 
                  <>
                    <TextField
                      label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                      value={context[formElement.name]}
                      onChange={(e) => {
                        setContext({ ...context, [formElement.name]: e.target.value });
                      }
                      } />
                    <HostnameChecker hostname={context[formElement.name]} />
                  </>
                : formElement.type === 'container' || formElement.type === 'container-full' ? 
                  <CosmosContainerPicker
                      name={formElement.name} 
                      formik={{
                        values: {
                          [formElement.name] : context[formElement.name]
                        },
                        errors: {},
                        setFieldValue: (name, value) => {
                          setContext({ ...context, [formElement.name]: value });
                        },
                      }}
                      nameOnly={formElement.type === 'container'}
                      label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                      onTargetChange={(_, name) => {
                        setContext({ ...context, [formElement['name-container']]: name });
                      }}
                  />
                  : formElement.type === 'error' || formElement.type === 'info' || formElement.type === 'warning' ?
                  <Alert severity={formElement.type}>
                    { service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                  </Alert>
                  : formElement.type === 'path' ?
                    <Stack direction={"row"} spacing={2}>
                      <FilePickerButton onPick={(path) => {
                        if(path)
                          setContext({ ...context, [formElement.name]: path });
                      }} size="150%" select="folder" />
                      <TextField
                      style={{ width: '100%' }}
                      label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                      value={context[formElement.name]}
                      onChange={(e) => {
                        setContext({ ...context, [formElement.name]: e.target.value });
                      }} />   
                    </Stack>
                  : <TextField
                    label={ service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage]?.['form.'+formElement.name+'.label'] || service['cosmos-installer']?.translation?.[i18n?.resolvedLanguage.substr?.(0,2)]?.['form.'+formElement.name+'.label'] || formElement.label }
                    value={context[formElement.name]}
                    onChange={(e) => {
                      setContext({ ...context, [formElement.name]: e.target.value });
                    }} />
              })}

              {Object.keys(hostnames).map((serviceIndex) => {
                const service = hostnames[serviceIndex];
                return Object.keys(service).map((hostIndex) => {
                  const hostname = service[hostIndex];
                  return <>
                    <FormLabel>{t('mgmt.servApps.newContainer.chooseUrl')} {hostname.name}</FormLabel>
                    <div style={{ opacity: 0.9, fontSize: '0.8em', textDecoration: 'italic' }}
                    >{hostname.description}</div>
                    <TextField key={serviceIndex + hostIndex} label="Hostname" value={hostname.host} onChange={(e) => {
                      hostnames[serviceIndex][hostname.name].host = e.target.value;
                      setHostnames({...hostnames});
                    }} />
                    <HostnameChecker hostname={hostname.host} />
                  </>
                })
              })}

              {service && service.services && Object.values(service.services).map((value) => {
                return <CosmosCollapse title={t('mgmt.servApps.newContainer.customize', {container_name: value.container_name})}>
                  <Stack spacing={2}>
                    <DockerContainerSetup
                      newContainer
                      containerInfo={{
                        Name: '',
                        Image: '',
                        Config: {
                          Env: value.environment || [],
                          Labels: value.labels || {},
                          User: value.user || '',
                        },
                        HostConfig: {
                          RestartPolicy: {},
                          Devices: value.devices || [],
                        }
                      }}
                      OnChange={(containerInfo) => {
                        setOverrides({
                          ...overrides,
                          [value.container_name]: {
                            ...overrides[value.container_name],
                            environment: containerInfo.envVars,
                            labels: containerInfo.labels,
                            devices: containerInfo.devices,
                          }
                        })
                      }}
                      noCard
                      installer
                    />
                    <CosmosFormDivider title={t('mgmt.servapps.networks.volumes')} />
                    <VolumeContainerSetup
                      newContainer
                      frozenVolumes={service['cosmos-installer'] && service['cosmos-installer']['frozen-volumes'] || []}
                      containerInfo={{
                        HostConfig: {
                          Binds: [],
                          Mounts: value.volumes && Object.keys(value.volumes).map(k => {
                            return {
                              type: value.volumes[k].type || (k.startsWith('/') ? 'bind' : 'volume'),
                              source: value.volumes[k].source || "",
                              target: value.volumes[k].target || "",
                            }
                          }) || [],
                        }
                      }}
                      OnChange={(containerInfo, volumes) => {
                        setOverrides({
                          ...overrides,
                          [value.container_name]: {
                            ...overrides[value.container_name],
                            volumes: containerInfo.volumes.map((v, k) => {
                              return {
                                type: v.type,
                                source: v.source,
                                target: v.target,
                                existing: v.type == 'volume' && volumes.find(v2 => v2.source === v.name),
                              }
                            })
                          }
                        })
                      }}
                      noCard
                    />
                  </Stack>
                </CosmosCollapse>
              })}

            </>)}
          </Stack></>}
          
          {step === 0 && dockerComposeInit && dockerCompose == '' && <Stack spacing={2} alignItems={'center'} style={{paddingTop: '20px'}}>
            <CircularProgress />
          </Stack>}

          {step === 1 && <Stack spacing={2}>
            <NewDockerService service={service} refresh={refresh} />
          </Stack>}
        </DialogContentText>
      </DialogContent>
      {(installerInit && service.minVersion && isNewerVersion(service.minVersion)) ?
      <Alert severity="error" icon={<WarningOutlined />}>
        {t('mgmt.servApps.newContainer.cosmosOutdatedError')}
      </Alert>
      : 
      (!isLoading && <DialogActions>
        <Button onClick={() => {
          setOpenModal(false);
          setStep(0);
          setDockerCompose('');
                setComposeDisplay(null);
          setYmlError('');
          setInstaller(false);
          setServiceName(null);
          setContext({});
          setHostnames({});
          setOverrides({});
        }}>{t('global.close')}</Button>
        <Button disabled={!dockerCompose || ymlError || hostnameErrors()} onClick={() => {
          if (step === 0) {
            setStep(1);
          } else {
            setStep(0);
          }
        }}>
          {step === 0 && t('global.next')}
          {step === 1 && t('global.backAction')}
        </Button>
      </DialogActions>)}
    </Dialog>

    <PermissionGuard permission={PERM_RESOURCES}>
      <ResponsiveButton
        color="primary"
        onClick={() => {
          openModalFunc();
        }}
        variant={(installerInit ? "contained" : "outlined")}
        startIcon={(installerInit ? <ArrowDownOutlined /> : <ArrowUpOutlined />)}
      >
        {installerInit ? t('mgmt.servapps.compose.installButton') : t('mgmt.servapps.importComposeFileButton')}
      </ResponsiveButton>
    </PermissionGuard>
    
  </>;
};

export default DockerComposeImport;
