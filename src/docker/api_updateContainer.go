package docker

import (
	"encoding/json"
	"net/http"
	"os"
	"fmt"
	"strings"

	"github.com/azukaar/cosmos-server/src/utils"
	containerType "github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
	"github.com/docker/go-units"
	"github.com/gorilla/mux"
)

type ContainerForm struct {
	Image          string            `json:"image"`
	User 				   string    `json:"user"`
	RestartPolicy  string            `json:"restartPolicy"`
	Env            []string          `json:"envVars"`
	Devices        []string          `json:"devices"`
	Labels         map[string]string `json:"labels"`
	PortBindings   nat.PortMap       `json:"portBindings"`
	Volumes        []CosmosMount     `json:"volumes"`
	// we make this a int so that we can ignore 0
	Interactive    int               `json:"interactive"`
	NetworkMode 	 string           `json:"networkMode"`
	// DNS replaces the DNS servers of the container when sent, an empty list for the default of Docker
	DNS            []string          `json:"dns"`
	MemLimit       string            `json:"memLimit"`
	CPUs           float64           `json:"cpus"`
}

// UpdateContainerRoute godoc
// @Summary Update a Docker container's settings
// @Tags docker
// @Accept json
// @Produce json
// @Param containerId path string true "Container ID or name"
// @Param body body ContainerForm true "Container update payload"
// @Security BearerAuth
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.HTTPErrorResult
// @Failure 403 {object} utils.HTTPErrorResult
// @Failure 500 {object} utils.HTTPErrorResult
// @Router /api/servapps/{containerId}/update [post]
func UpdateContainerRoute(w http.ResponseWriter, req *http.Request) {
	if utils.CheckPermissions(w, req, utils.PERM_RESOURCES) != nil {
		return
	}

	utils.Log("UpdateContainer" + "Updating container")

	if req.Method == "POST" {
		errD := Connect()
		if errD != nil {
			utils.Error("UpdateContainer", errD)
			utils.HTTPError(w, "Internal server error: "+errD.Error(), http.StatusInternalServerError, "DS002")
			return
		}

		vars := mux.Vars(req)
		containerName := utils.SanitizeSafe(vars["containerId"])
		
		if utils.IsInsideContainer && containerName == os.Getenv("HOSTNAME") {
			utils.Error("SecureContainerRoute - Container cannot update itself", nil)
			utils.HTTPError(w, "Container cannot update itself", http.StatusBadRequest, "DS003")
			return
		}

		container, err := DockerClient.ContainerInspect(DockerContext, containerName)
		if err != nil {
			utils.Error("UpdateContainer", err)
			utils.HTTPError(w, "Internal server error: "+err.Error(), http.StatusInternalServerError, "DS002")
			return
		}

		var form ContainerForm
		err = json.NewDecoder(req.Body).Decode(&form)
		if err != nil {
			utils.Error("UpdateContainer", err)
			utils.HTTPError(w, "Invalid JSON", http.StatusBadRequest, "DS003")
			return
		}

		// Update container settings
		if(form.Image != "") {
			container.Config.Image = form.Image
		}
		if(form.RestartPolicy != "") {
			// THIS IS HACK BECAUSE USER IS NULLABLE, BETTER SOLUTION TO COME
			container.Config.User = form.User
			container.HostConfig.RestartPolicy = containerType.RestartPolicy{Name: containerType.RestartPolicyMode(form.RestartPolicy)}
		}
		if(form.Env != nil) {
			container.Config.Env = form.Env
		}
		
		if(form.Devices != nil) {
			container.HostConfig.Devices = []containerType.DeviceMapping{}
			for _, device := range form.Devices {
				deviceHost := strings.Split(device, ":")[0]
				deviceCont := deviceHost

				if strings.Contains(device, ":") {
					deviceCont = strings.Split(device, ":")[1]
				}

				container.HostConfig.Devices = append(container.HostConfig.Devices, containerType.DeviceMapping{
					PathOnHost:        deviceHost,
					PathInContainer:   deviceCont,
					CgroupPermissions: "rwm",
				})
			}
		}

		if(form.Labels != nil) {
			// The form replaces the whole label map. The internal Hjson comment
			// labels are not user config, so the update forms never carry them
			// (and the configured export hides them): bring the ones the running
			// container has back, or a save here silently drops every persisted
			// Hjson comment.
			container.Config.Labels = preserveComposeCommentLabels(form.Labels, container.Config.Labels)
		}

		if(form.PortBindings != nil) {
			utils.Debug(fmt.Sprintf("UpdateContainer: PortBindings: %v", form.PortBindings))
			container.HostConfig.PortBindings = form.PortBindings
			container.Config.ExposedPorts = make(map[nat.Port]struct{})
			for port := range form.PortBindings {
				container.Config.ExposedPorts[port] = struct{}{}
			}
		}
		if(form.Volumes != nil) {
			container.HostConfig.Mounts = ToDockerMountSlice(form.Volumes)
			container.HostConfig.Binds = []string{}
		}
		if(form.Interactive != 0) {
			container.Config.Tty = form.Interactive == 2
			container.Config.OpenStdin = form.Interactive == 2
		}
		if(form.NetworkMode != "") {
			container.HostConfig.NetworkMode = containerType.NetworkMode(form.NetworkMode)
			// if not bridge, remove mac address
			if form.NetworkMode != "bridge" &&
				 form.NetworkMode != "default" {
					container.Config.MacAddress = ""
			}
			// update cosmos-force-network-mode label
			if container.Config.Labels == nil {
				container.Config.Labels = make(map[string]string)
			}
			container.Config.Labels["cosmos-force-network-mode"] = form.NetworkMode
		}
		if form.DNS != nil {
			container.HostConfig.DNS = form.DNS
		}

		// Resource constraints
		if form.MemLimit != "" {
			memLimit, err := units.RAMInBytes(form.MemLimit)
			if err != nil {
				utils.Error("UpdateContainer: Invalid mem_limit", err)
				utils.HTTPError(w, "Invalid memory limit: "+err.Error(), http.StatusBadRequest, "DS003")
				return
			}
			container.HostConfig.Resources.Memory = memLimit
		} else {
			container.HostConfig.Resources.Memory = 0
			container.HostConfig.Resources.MemorySwap = 0
		}

		if form.CPUs > 0 {
			container.HostConfig.Resources.NanoCPUs = int64(form.CPUs * 1e9)
		} else {
			container.HostConfig.Resources.NanoCPUs = 0
		}

		// docker must not auto-restart a container Cosmos put to sleep
		if IsLazyLabels(container.Config.Labels) {
			container.HostConfig.RestartPolicy = containerType.RestartPolicy{Name: containerType.RestartPolicyMode("no")}
		}

		_, err = EditContainer(container.ID, container, false)
		if err != nil {
			utils.Error("UpdateContainer: EditContainer", err)
			utils.HTTPError(w, "Internal server error: "+err.Error(), http.StatusInternalServerError, "DS004")
			return
		}

		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "OK",
		})
	} else {
		utils.Error("UpdateContainer: Method not allowed " + req.Method, nil)
		utils.HTTPError(w, "Method not allowed", http.StatusMethodNotAllowed, "HTTP001")
		return
	}
}